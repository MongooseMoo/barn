//go:build opprofile

package vm

import (
	"bytes"
	"encoding/json"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
	"github.com/google/pprof/profile"
)

// Time in a slow builtin must be billed to its own instruction, and the label
// must be gone once the loop returns.
func TestOpProfileBillsTheRunningInstruction(t *testing.T) {
	defer OpMode.Store(OpOff)
	m, compile := newParityVM(t)
	prog := compile("s = \"\";\nfor i in [1..20000]\ns = s + tostr(i);\nendfor\nfor i in [1..600]\nx = strsub(s + tostr(i), \"9\", \"10\");\nendfor\nreturn length(x);")
	OpMode.Store(OpLabel)
	before := getProfLabel()
	var cpu bytes.Buffer
	if err := pprof.StartCPUProfile(&cpu); err != nil {
		t.Skip(err)
	}
	if res := m.Run(prog); res.Flow != types.FlowReturn {
		t.Fatalf("program ended with %v %v", res.Flow, res.Val)
	}
	pprof.StopCPUProfile()
	if getProfLabel() != before {
		t.Fatal("the instruction label outlived the loop")
	}
	var programs bytes.Buffer
	if err := WriteOpPrograms(&programs, m.Builtins.Registry()); err != nil {
		t.Fatal(err)
	}
	at := map[string]OpInstruction{}
	for dec := json.NewDecoder(&programs); dec.More(); {
		var p OpProgram
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		for _, in := range p.Code {
			at[strconv.FormatInt(p.ID, 10)+":"+strconv.Itoa(in.IP)] = in
		}
	}
	prof, err := profile.Parse(&cpu)
	if err != nil {
		t.Fatal(err)
	}
	var total, strsub int64
	for _, s := range prof.Sample {
		if op := s.Label[LabelOp]; len(op) == 1 {
			total += s.Value[0]
			if in := at[op[0]]; strings.EqualFold(in.Arg, "strsub") && in.Line == 6 {
				strsub += s.Value[0]
			}
		}
	}
	t.Logf("%d labelled samples, %d in strsub", total, strsub)
	if total < 10 || strsub*2 < total {
		t.Fatalf("strsub has %d of %d labelled samples, want most", strsub, total)
	}
}

// The loop runs a variable load together with the property read or verb call
// after it. Both must be recorded.
func TestOpProfileCountsFusedInstructions(t *testing.T) {
	defer OpMode.Store(OpOff)
	m, compile := newParityVM(t)
	prog := compile("o = #0; for i in [1..50]; x = `o.name ! ANY => 0'; endfor; return x;")
	OpMode.Store(OpCount)
	m.Run(prog)
	e, ok := opPrograms.Load(prog)
	if !ok {
		t.Fatal("the program was not recorded")
	}
	var programs bytes.Buffer
	if err := WriteOpPrograms(&programs, m.Builtins.Registry()); err != nil {
		t.Fatal(err)
	}
	for dec := json.NewDecoder(&programs); dec.More(); {
		var p OpProgram
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		if p.ID != e.(*opProgram).id {
			continue
		}
		for _, in := range p.Code {
			if in.Op == "GET_PROP" {
				if in.Count != 50 {
					t.Fatalf("GET_PROP ran %d times, want 50", in.Count)
				}
				return
			}
		}
	}
	t.Fatal("no GET_PROP in the program")
}
