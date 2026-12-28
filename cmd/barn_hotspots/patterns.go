package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
)

// pattern is code of one shape, wherever it occurs.
type pattern struct {
	shape   string
	nanos   int64
	sites   int
	verbs   map[string]int64
	example string
	most    int64 // time of the example
}

type patternSet map[string]*pattern

func (s patternSet) add(shape, verb, example string, nanos int64) {
	if nanos == 0 {
		return
	}
	p := s[shape]
	if p == nil {
		p = &pattern{shape: shape, verbs: map[string]int64{}}
		s[shape] = p
	}
	p.nanos += nanos
	p.sites++
	p.verbs[verb] += nanos
	if nanos > p.most {
		p.most, p.example = nanos, example
	}
}

func (s patternSet) ranked(minVerbs int) []*pattern {
	var out []*pattern
	for _, p := range s {
		if len(p.verbs) >= minVerbs {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b *pattern) int {
		return cmp.Or(cmp.Compare(b.nanos, a.nanos), cmp.Compare(a.shape, b.shape))
	})
	return out
}

const (
	shortestSequence = 2
	longestSequence  = 8
)

// ends reports whether control never falls through to the next instruction.
func ends(op string) bool {
	return strings.HasPrefix(op, "RETURN") || op == "JUMP_WIDE" || op == "LOOP_WIDE" || op == "FOR_RANGE_NEXT_WIDE" || op == "UNWIND_JUMP"
}

type window struct {
	p          *program
	start, end int
}

// sequences picks runs of consecutive instructions one at a time. Each pick is
// the sequence with the most time not yet claimed by an earlier one, so the
// rows add up. An instruction with a claimed neighbour can still be picked
// from a different sequence.
func (c *census) sequences(minVerbs, top int) []*pattern {
	windows := map[string][]window{}
	for _, p := range c.programs {
		for start := range p.Code {
			if p.Code[start].Op == "TICKS" {
				continue // part of the instruction after it
			}
			var shape strings.Builder
			var nanos int64
			n := 0
			for at := start; n < longestSequence && at < len(p.Code); at++ {
				in := &p.Code[at]
				if in.Op == "TICKS" {
					continue
				}
				if n++; n != 1 {
					shape.WriteString(" | ")
				}
				shape.WriteString(in.kind())
				nanos += in.nanos
				if n >= shortestSequence && nanos != 0 {
					windows[shape.String()] = append(windows[shape.String()], window{p, start, at + 1})
				}
				if ends(in.Op) {
					break
				}
			}
		}
	}
	for shape, sites := range windows {
		verbs := map[string]bool{}
		for _, s := range sites {
			verbs[s.p.name()] = true
		}
		if len(verbs) < minVerbs {
			delete(windows, shape)
		}
	}
	claimed := map[*instruction]bool{}
	measure := func(shape string) *pattern {
		set := patternSet{}
		counted := map[*instruction]bool{}
		for _, s := range windows[shape] {
			var nanos int64
			for i := s.start; i < s.end; i++ {
				if in := &s.p.Code[i]; !claimed[in] && !counted[in] {
					counted[in] = true
					nanos += in.nanos
				}
			}
			line := s.p.Code[s.start].Line
			set.add(shape, s.p.name(), fmt.Sprintf("%s:%d  %s", s.p.name(), line, s.p.sourceLine(line)), nanos)
		}
		return set[shape]
	}
	// Claiming only lowers a sequence's time, so an old value is an upper
	// bound: re-measure from the top until one keeps its place.
	type bound struct {
		shape string
		nanos int64
	}
	var queue []bound
	for shape := range windows {
		if m := measure(shape); m != nil {
			queue = append(queue, bound{shape, m.nanos})
		}
	}
	order := func(a, b bound) int {
		return cmp.Or(cmp.Compare(b.nanos, a.nanos), cmp.Compare(len(a.shape), len(b.shape)), cmp.Compare(a.shape, b.shape))
	}
	slices.SortFunc(queue, order)
	var picked []*pattern
	for len(queue) != 0 && len(picked) < top {
		head := queue[0]
		queue = queue[1:]
		m := measure(head.shape)
		if m == nil || len(m.verbs) < minVerbs {
			continue
		}
		if len(queue) != 0 && m.nanos < queue[0].nanos {
			b := bound{head.shape, m.nanos}
			at, _ := slices.BinarySearchFunc(queue, b, order)
			queue = slices.Insert(queue, at, b)
			continue
		}
		picked = append(picked, m)
		for _, s := range windows[head.shape] {
			for i := s.start; i < s.end; i++ {
				claimed[&s.p.Code[i]] = true
			}
		}
	}
	return picked
}

type printer struct {
	w     io.Writer
	total int64
	top   int
	err   error
}

func (p *printer) printf(format string, args ...any) {
	if _, err := fmt.Fprintf(p.w, format, args...); err != nil && p.err == nil {
		p.err = err
	}
}

func share(nanos, total int64) string {
	if total == 0 {
		return "0%"
	}
	return fmt.Sprintf("%.2f%%", float64(nanos)*100/float64(total))
}

func (p *printer) heading(text string) { p.printf("\n## %s\n\n", text) }

func clip(s string) string {
	if r := []rune(s); len(r) > 180 {
		return string(r[:180]) + "..."
	}
	return s
}

func (t table) ranked() []string {
	var keys []string
	for k, v := range t {
		if v != 0 {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b string) int { return cmp.Or(cmp.Compare(t[b], t[a]), cmp.Compare(a, b)) })
	return keys
}

func (p *printer) table(t table, runs table) {
	keys := t.ranked()
	var sum int64
	for _, k := range keys {
		sum += t[k]
	}
	p.printf("%d rows, %s of all CPU time\n", len(keys), share(sum, p.total))
	for _, k := range keys[:min(p.top, len(keys))] {
		p.printf("%8s  %8.2fs  %s", share(t[k], p.total), float64(t[k])/1e9, clip(k))
		if runs[k] != 0 {
			p.printf("  [%d runs counted]", runs[k])
		}
		p.printf("\n")
	}
}

// nested lists the largest parts of each of the largest rows of t.
func (p *printer) nested(t table, parts map[string]table) {
	const rows, each = 12, 8
	keys := t.ranked()
	for _, k := range keys[:min(rows, len(keys))] {
		p.printf("%8s  %s\n", share(t[k], p.total), k)
		names := parts[k].ranked()
		for _, name := range names[:min(each, len(names))] {
			p.printf("            %5s of it  %s\n", share(parts[k][name], t[k]), name)
		}
	}
}

func (p *printer) patterns(rows []*pattern) {
	for i, r := range rows {
		if i == p.top {
			break
		}
		p.printf("%8s  %d places in %d verbs  %s\n            most in %s\n", share(r.nanos, p.total), r.sites, len(r.verbs), clip(r.shape), clip(r.example))
	}
}
