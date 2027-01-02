package builtins

import (
	"errors"
	"regexp/syntax"
	"strings"
	"time"
	"unicode/utf8"
)

// A failure point in regexpr.c restores only the program counter and
// subject position. A completed capture survives a failed alternative,
// both for the returned coordinates and for subsequent references.
// Run these patterns over Go's compiled instructions, keeping the
// registers outside the failure stack.
type mooRegisterProgram struct {
	prog *syntax.Prog
	// Positive entries write captures. Negative entries are synthetic
	// captures for references, assertions and atomic repeats.
	slots         []int
	captures      int
	fold, reverse bool
}

// Go syntax cannot parse lookaround. Give the four assertions emitted
// by the translator their own instructions without using a MOO register.
var mooRegisterAssertions = strings.NewReplacer(
	mooAssertBoundary, "(?P<boundary>)",
	mooAssertInterior, "(?P<interior>)",
	mooAssertStart, "(?P<start>)",
	mooAssertEnd, "(?P<end>)",
)

const (
	mooBoundarySlot = -10 - iota // -1 through -9 read backreferences
	mooInteriorSlot
	mooStartSlot
	mooEndSlot
	mooAtomicSlot
)

func mooWordAssertion(slot int, text string, pos int) bool {
	word := func(c byte) bool { return c != '_' && syntax.IsWordChar(rune(c)) }
	left := pos > 0 && word(text[pos-1])
	right := pos < len(text) && word(text[pos])
	switch slot {
	case mooBoundarySlot:
		return pos == 0 || pos == len(text) || left != right
	case mooInteriorSlot:
		return pos > 0 && pos < len(text) && left != right
	case mooStartSlot:
		return !left && right
	case mooEndSlot:
		return left && !right
	}
	return false
}

func compileMOORegisters(pattern string, fold, reverse bool) *mooRegisterProgram {
	if !strings.Contains(pattern, "|") || !strings.Contains(pattern, ")") {
		return nil
	}
	// Represent backreferences as empty named captures while parsing.
	// Skip quoted backslashes, so literal text cannot create a read.
	var out strings.Builder
	last := 0
	inClass := false
	for i := 0; i+1 < len(pattern); i++ {
		switch pattern[i] {
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '(':
			if !inClass && strings.HasPrefix(pattern[i:], "(?>") {
				out.WriteString(pattern[last:i])
				out.WriteString("(?P<atomic>")
				i += 2
				last = i + 1
			}
		}
		if pattern[i] != '\\' {
			continue
		}
		if i+4 < len(pattern) && pattern[i+1:i+3] == "k<" && pattern[i+3] >= '1' && pattern[i+3] <= '9' && pattern[i+4] == '>' {
			out.WriteString(pattern[last:i])
			out.WriteString("(?P<ref")
			out.WriteByte(pattern[i+3])
			out.WriteString(">)")
			i += 4
			last = i + 1
		} else {
			i++
		}
	}
	if last != 0 {
		out.WriteString(pattern[last:])
		pattern = out.String()
	}
	tree, err := syntax.Parse(mooRegisterAssertions.Replace(pattern), syntax.Perl)
	if err != nil || !mooAlternativeWrites(tree, false) {
		return nil
	}
	prog, err := syntax.Compile(tree.Simplify())
	if err != nil {
		return nil
	}
	names := tree.CapNames()
	slots := make([]int, len(names))
	n := 0
	for i, name := range names {
		if i == 0 {
			continue
		}
		switch name {
		case "":
			n++
			slots[i] = n
		case "boundary":
			slots[i] = mooBoundarySlot
		case "interior":
			slots[i] = mooInteriorSlot
		case "start":
			slots[i] = mooStartSlot
		case "end":
			slots[i] = mooEndSlot
		case "atomic":
			slots[i] = mooAtomicSlot
		default:
			slots[i] = -int(name[3] - '0')
		}
	}
	return &mooRegisterProgram{prog, slots, min(n, 9), fold, reverse}
}

// An alternative can leave a register behind only if a non-final
// branch contains an actual capture.
func mooAlternativeWrites(tree *syntax.Regexp, canFallBack bool) bool {
	if canFallBack && tree.Op == syntax.OpCapture && tree.Name == "" {
		return true
	}
	for i, sub := range tree.Sub {
		if mooAlternativeWrites(sub, canFallBack || tree.Op == syntax.OpAlternate && i+1 < len(tree.Sub)) {
			return true
		}
	}
	return false
}

type mooFailure struct {
	pc  uint32
	pos int
}

// A nonnegative at restricts the search to one known start.
func (p *mooRegisterProgram) find(text string, at int) ([]int, error) {
	deadline := time.Now().Add(pcreMatchTimeout)
	var failures []mooFailure
	var repeatBase int
	// Only declared MOO groups have offsets. buildMatchResult supplies
	// the placeholders for unused registers in the public result.
	loc := make([]int, 2*(1+p.captures))
	var open [10]int
	start := max(at, 0)
	if p.reverse {
		start = len(text)
	}
	steps := 0
	for {
		for i := range loc {
			loc[i] = -1
		}
		loc[0] = start
		pc, pos := uint32(p.prog.Start), start
		for {
			steps++
			if steps%1024 == 0 && time.Now().After(deadline) {
				return nil, errors.New("match timeout")
			}
			inst := &p.prog.Inst[pc]
			pc = inst.Out
			switch inst.Op {
			case syntax.InstMatch:
				loc[1] = pos
				if p.reverse {
					// Preserve the greedy prefix and wrapper layout expected
					// by the rightmost search, including the whole match.
					return append([]int{0, pos}, loc...), nil
				}
				return loc, nil
			case syntax.InstNop:
				continue
			case syntax.InstAlt, syntax.InstAltMatch:
				// The stock stack starts at 128 and doubles while the
				// next allocation would not exceed MAX_FAILURES (100000).
				if len(failures) >= 65536 {
					return nil, errors.New("match failure stack exhausted")
				}
				failures = append(failures, mooFailure{inst.Arg, pos})
				continue
			case syntax.InstCapture:
				slot := p.slots[inst.Arg/2]
				if slot == mooAtomicSlot {
					// The translator commits only straight-line repeats, so
					// these groups never nest. On exit discard just the
					// repeat's choices, leaving outer alternatives available.
					if inst.Arg%2 == 0 {
						repeatBase = len(failures)
					} else {
						failures = failures[:repeatBase]
					}
					continue
				}
				if slot < 0 {
					if inst.Arg%2 != 0 {
						continue
					}
					if slot <= mooBoundarySlot {
						if mooWordAssertion(slot, text, pos) {
							continue
						}
						break
					}
					i := -2 * slot
					if i < len(loc) && loc[i] >= 0 && loc[i+1] >= loc[i] {
						ref := text[loc[i]:loc[i+1]]
						if strings.HasPrefix(text[pos:], ref) {
							pos += len(ref)
							continue
						}
						if p.fold {
							if next, ok := mooFoldedReference(text, pos, ref); ok {
								pos = next
								continue
							}
						}
					}
					break
				}
				if slot < len(open) {
					if inst.Arg%2 == 0 {
						open[slot] = pos
					} else {
						loc[slot*2], loc[slot*2+1] = open[slot], pos
					}
				}
				continue
			case syntax.InstEmptyWidth:
				before, after := rune(-1), rune(-1)
				if pos > 0 {
					before, _ = utf8.DecodeLastRuneInString(text[:pos])
				}
				if pos < len(text) {
					after, _ = utf8.DecodeRuneInString(text[pos:])
				}
				if inst.MatchEmptyWidth(before, after) {
					continue
				}
			case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
				if pos < len(text) {
					r, width := utf8.DecodeRuneInString(text[pos:])
					if inst.MatchRune(r) {
						pos += width
						continue
					}
				}
			}
			n := len(failures)
			if n == 0 {
				break
			}
			pc, pos = failures[n-1].pc, failures[n-1].pos
			failures = failures[:n-1]
		}
		if at >= 0 {
			break
		}
		if p.reverse {
			if start == 0 {
				break
			}
			_, width := utf8.DecodeLastRuneInString(text[:start])
			start -= width
		} else {
			if start == len(text) {
				break
			}
			_, width := utf8.DecodeRuneInString(text[start:])
			start += width
		}
	}
	return nil, nil
}

func mooFoldedReference(text string, start int, ref string) (int, bool) {
	end := start
	for range ref {
		_, size := utf8.DecodeRuneInString(text[end:])
		if size == 0 {
			return start, false
		}
		end += size
	}
	return end, strings.EqualFold(text[start:end], ref)
}
