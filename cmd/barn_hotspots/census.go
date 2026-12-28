package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/google/pprof/profile"
)

type instruction struct {
	IP    int    `json:"ip"`
	Line  int    `json:"line"`
	Op    string `json:"op"`
	Arg   string `json:"arg"`
	Count int64  `json:"n"`

	nanos, runs int64
}

type program struct {
	ID     int64         `json:"id"`
	Loc    int64         `json:"loc"`
	Verb   string        `json:"verb"`
	Source []string      `json:"source"`
	Code   []instruction `json:"code"`

	at map[int]int // ip to index in Code
}

func (p *program) name() string { return "#" + strconv.FormatInt(p.Loc, 10) + ":" + p.Verb }

// key identifies the same code across runs, whose program IDs differ.
func (p *program) key() string {
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%s\x00", p.Loc, strings.Join(p.Source, "\n"))
	for _, in := range p.Code {
		fmt.Fprintf(h, "%d %d %s %s\n", in.IP, in.Line, in.Op, in.Arg)
	}
	return string(h.Sum(nil))
}

// kind names an instruction; a builtin call names its builtin.
func (in *instruction) kind() string {
	if in.Op == "CALL_BUILTIN" {
		return in.Op + " " + in.Arg
	}
	return in.Op
}

type table map[string]int64

type census struct {
	programs                          map[string]*program
	total, inVM                       int64
	areas, layers, owners, cumulative table
	inside                            map[string]table // instruction kind to owners
}

func newCensus() *census {
	return &census{programs: map[string]*program{}, areas: table{}, layers: table{}, owners: table{}, cumulative: table{}, inside: map[string]table{}}
}

func readPrograms(path string) ([]*program, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var programs []*program
	for dec := json.NewDecoder(f); ; {
		p := &program{}
		if err := dec.Decode(p); errors.Is(err, io.EOF) {
			return programs, nil
		} else if err != nil {
			return nil, err
		}
		programs = append(programs, p)
	}
}

func (c *census) merge(p *program) *program {
	key := p.key()
	if known := c.programs[key]; known != nil {
		return known
	}
	p.at = make(map[int]int, len(p.Code))
	for i := range p.Code {
		p.at[p.Code[i].IP] = i
		// A TICKS prefix and the instruction it prices run as one, at the
		// prefix's address. Bill the instruction.
		if p.Code[i].Op == "TICKS" && i+1 < len(p.Code) {
			p.at[p.Code[i].IP] = i + 1
		}
	}
	c.programs[key] = p
	return p
}

func (c *census) readCounts(path string) error {
	programs, err := readPrograms(path)
	if err != nil {
		return err
	}
	for _, p := range programs {
		merged := c.merge(p)
		for i := range p.Code {
			merged.Code[merged.at[p.Code[i].IP]].runs += p.Code[i].Count
		}
	}
	return nil
}

func (c *census) readProfile(prefix string) error {
	programs, err := readPrograms(prefix + ".programs.jsonl")
	if err != nil {
		return err
	}
	byID := map[string]*program{}
	for _, p := range programs {
		byID[strconv.FormatInt(p.ID, 10)] = c.merge(p)
	}
	f, err := os.Open(prefix + ".cpu.pprof")
	if err != nil {
		return err
	}
	defer f.Close()
	prof, err := profile.Parse(f)
	if err != nil {
		return err
	}
	for _, s := range prof.Sample {
		nanos := s.Value[len(s.Value)-1]
		var in *instruction
		if label := s.Label["moo.op"]; len(label) == 1 {
			id, at, _ := strings.Cut(label[0], ":")
			ip, _ := strconv.Atoi(at)
			p := byID[id]
			if p == nil {
				return fmt.Errorf("sample names program %q, which is not in the programs file", label[0])
			}
			i, ok := p.at[ip]
			if !ok {
				return fmt.Errorf("sample names %q, which is not an instruction", label[0])
			}
			in = &p.Code[i]
		}
		c.add(functions(s), in, nanos, len(s.Label["moo.verb"]) != 0)
	}
	return nil
}

// functions lists a sample's functions, innermost first, inlined ones included.
func functions(s *profile.Sample) []string {
	var names []string
	for _, loc := range s.Location {
		for _, line := range loc.Line {
			names = append(names, line.Function.Name)
		}
	}
	return names
}

const module = "github.com/MongooseMoo/barn/"

func (c *census) add(stack []string, in *instruction, nanos int64, task bool) {
	c.total += nanos
	layer := layerOf(stack)
	switch {
	case layer == layerTagging:
		c.areas[layer] += nanos
		return // the measurement's own cost is in no other table
	case in != nil:
		c.areas["MOO instructions"] += nanos
		c.layers[layer] += nanos
		c.inVM += nanos
		in.nanos += nanos
	case task:
		c.areas["Around the VM, in a task: "+layer] += nanos
	default:
		c.areas["Outside tasks: "+layer] += nanos
	}
	seen := map[string]bool{}
	owner := ""
	for _, fn := range stack {
		name, ours := strings.CutPrefix(fn, module)
		if !ours || seen[name] {
			continue
		}
		if owner == "" {
			owner = name
		}
		seen[name] = true
		c.cumulative[name] += nanos
	}
	if owner == "" {
		owner = "(no Barn function) " + layer
	}
	c.owners[owner] += nanos
	if in != nil {
		if c.inside[in.kind()] == nil {
			c.inside[in.kind()] = table{}
		}
		c.inside[in.kind()][owner] += nanos
	}
}

const layerTagging = "This measurement's own cost"

// layers are tried in order; the first whose word is in any function of the
// stack names the work.
var layers = []struct {
	name  string
	words []string
}{
	{layerTagging, []string{"vm.(*opTagger)", "vm.setProfLabel", "vm.opEntry", "runtime_setProfLabel", "runtime.sigprof", "runtime.profileWriter", "runtime/pprof.", "profBuf"}},
	{"Garbage collection", []string{"runtime.gcBgMarkWorker", "runtime.gcAssistAlloc", "runtime.gcDrain", "runtime.bgsweep", "runtime.bgscavenge", "runtime.gcStart", "runtime.gcMark", "runtime.sweepone", "runtime.(*sweepLocked)", "runtime.wbBufFlush", "runtime.gcWriteBarrier"}},
	{"Allocating memory", []string{"runtime.mallocgc", "runtime.newobject", "runtime.growslice", "runtime.makeslice"}},
	{"Committing changes", []string{"store.(*StoreTxn).Commit", "store.(*StoreTxn).commit", "store.(*Store).commit"}},
	{"Goroutine scheduling and locks", []string{"runtime.schedule", "runtime.findRunnable", "runtime.park_m", "runtime.mcall", "runtime.gosched", "runtime.lock2", "runtime.futex", "runtime.sysmon", "runtime.ready", "sync.(*"}},
	{"Database store", []string{"barn/db/store."}},
	{"Builtin functions", []string{"barn/builtins."}},
	{"Values, lists and maps", []string{"barn/types."}},
	{"VM", []string{"barn/vm."}},
	{"Task engine", []string{"barn/engine.", "barn/task.", "barn/internal/admission", "barn/command."}},
}

func layerOf(stack []string) string {
	for _, l := range layers {
		for _, fn := range stack {
			for _, word := range l.words {
				if strings.Contains(fn, word) {
					return l.name
				}
			}
		}
	}
	return "Other Go code"
}

func (c *census) each(f func(p *program, in *instruction)) {
	for _, p := range c.programs {
		for i := range p.Code {
			f(p, &p.Code[i])
		}
	}
}

func (c *census) byKind() table {
	t := table{}
	c.each(func(_ *program, in *instruction) { t[in.kind()] += in.nanos })
	return t
}

func (c *census) kindCounts() table {
	t := table{}
	c.each(func(_ *program, in *instruction) { t[in.kind()] += in.runs })
	return t
}

func (c *census) byVerb() table {
	t := table{}
	c.each(func(p *program, in *instruction) { t[p.name()] += in.nanos })
	return t
}

// verbCalls counts runs of each verb's first instruction.
func (c *census) verbCalls() table {
	t := table{}
	for _, p := range c.programs {
		if len(p.Code) != 0 {
			t[p.name()] += p.Code[p.at[p.Code[0].IP]].runs
		}
	}
	return t
}

func (c *census) byLine() table {
	t := table{}
	c.each(func(p *program, in *instruction) {
		if in.nanos != 0 {
			t[fmt.Sprintf("%s:%d  %s", p.name(), in.Line, p.sourceLine(in.Line))] += in.nanos
		}
	})
	return t
}

func (p *program) sourceLine(n int) string {
	if n < 1 || n > len(p.Source) {
		return ""
	}
	return strings.TrimSpace(p.Source[n-1])
}
