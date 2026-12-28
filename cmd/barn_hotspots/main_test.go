package main

import (
	"bytes"
	"strings"
	"testing"
)

// sample programs: the same two lines under different names, on two objects.
func fixture() *census {
	c := newCensus()
	for i, names := range [][2]string{{"a", "list"}, {"b", "items"}} {
		p := &program{Loc: int64(i + 1), Verb: "go", Source: []string{
			"for " + names[0] + " in (this." + names[1] + ")",
			names[0] + ":poke(1);",
			"endfor",
		}}
		for at, op := range []string{"GET_VAR", "GET_PROP", "FOR_LIST_LOAD", "GET_VAR", "CALL_VERB", "POP"} {
			in := instruction{IP: at, Line: 1, Op: op}
			if at >= 3 {
				in.Line = 2
			}
			p.Code = append(p.Code, in)
		}
		m := c.merge(p)
		c.add([]string{module + "vm.(*VM).execute", "runtime.main"}, &m.Code[1], 30, true)
		c.add([]string{"runtime.mallocgc", module + "vm.(*VM).call"}, &m.Code[4], 10, true)
		c.add([]string{module + "vm.(*opTagger).set"}, &m.Code[4], 5, true)
	}
	c.add([]string{"runtime.gcBgMarkWorker"}, nil, 20, false)
	c.add([]string{module + "db/store.(*StoreTxn).Commit"}, nil, 40, true)
	return c
}

func TestEverySampleIsCountedOnce(t *testing.T) {
	c := fixture()
	sum := func(t table) (n int64) {
		for _, v := range t {
			n += v
		}
		return n
	}
	if c.total != 150 || sum(c.areas) != 150 {
		t.Fatalf("total %d, areas %v", c.total, c.areas)
	}
	if c.areas[layerTagging] != 10 || c.areas["MOO instructions"] != 80 ||
		c.areas["Outside tasks: Garbage collection"] != 20 || c.areas["Around the VM, in a task: Committing changes"] != 40 {
		t.Fatalf("areas %v", c.areas)
	}
	for name, got := range map[string]int64{"layers": sum(c.layers), "kinds": sum(c.byKind()), "verbs": sum(c.byVerb()), "lines": sum(c.byLine())} {
		if got != 80 {
			t.Errorf("%s sum to %d, want 80", name, got)
		}
	}
	if got := sum(c.owners); got != 140 {
		t.Errorf("owners sum to %d, want all but the measurement", got)
	}
}

func TestSequencesClaimEachInstructionOnce(t *testing.T) {
	rows := fixture().sequences(2, 10)
	var sum int64
	for _, r := range rows {
		sum += r.nanos
		if len(r.verbs) != 2 {
			t.Errorf("%s is in %d verbs", r.shape, len(r.verbs))
		}
	}
	if len(rows) == 0 || sum != 80 || rows[0].nanos != 80 {
		t.Fatalf("sequences claim %d in %d rows, want the whole 80 first", sum, len(rows))
	}
}

func TestShapesIgnoreVariableNames(t *testing.T) {
	s := fixture().shapes()
	bare := s.bare.ranked(2)
	if len(bare) != 2 || bare[0].shape != "for v1 in (this.PROP)" || bare[0].nanos != 60 || bare[1].shape != "v1:VERB(INT);" {
		t.Fatalf("bare shapes %+v", bare)
	}
	if named := s.named.ranked(2); len(named) != 1 || named[0].shape != "v1:poke(INT);" {
		t.Fatalf("named shapes %+v", named)
	}
	if loops := s.loops.ranked(2); len(loops) != 1 || loops[0].nanos != 80 {
		t.Fatalf("loops %+v, want header and body", loops)
	}
	if s.unmatched != 0 || s.unparsed != 0 {
		t.Fatalf("unmatched %d, unparsed %d", s.unmatched, s.unparsed)
	}
}

func TestReportWritesEveryTable(t *testing.T) {
	var out bytes.Buffer
	if err := fixture().report(&out, 5, 2); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "\n## "); n != 13 {
		t.Fatalf("%d tables:\n%s", n, out.String())
	}
}
