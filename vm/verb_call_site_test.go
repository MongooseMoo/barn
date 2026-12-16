package vm

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/compiler"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/sourcekey"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestVerbCallSiteWaifRebindsValueAndCode(t *testing.T) {
	store := propertyReadTestStore(t)
	txn := store.DirectTxn()
	if ec := txn.DefineProperty(0, ":field", dbstore.NewProperty(types.NewInt(4), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	for i, name := range []string{"first", "second"} {
		w := types.NewWaif(0, 0).SetProperty("field", types.NewInt(int64(i+1)))
		store.RegisterWaif(0, w)
		if ec := txn.DefineProperty(0, name, dbstore.NewProperty(w, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	if _, ec := store.AddVerb(0, dbstore.NewVerb([]string{":probe"}, 0, dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, []string{"return this.FiElD;"})); ec != types.E_NONE {
		t.Fatal(ec)
	}
	r := BuildVMRegistry()
	p, diags := r.Compiler().CompileMOO([]string{"sum=0; for w in ({#0.first,#0.second}) sum=sum+w:probe(); endfor return sum;"})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	for _, want := range []int64{3, 3, 23} {
		if want == 23 {
			if ec := txn.SetVerbCode(0, ":probe", []string{"return this.FiElD+10;"}); ec != types.E_NONE {
				t.Fatal(ec)
			}
		}
		ctx := task.NewContext()
		ctx.StoreTxn = store.BeginSnapshot(0)
		res := runCompiledBytecodeProgram(p, r, store, ctx)
		ctx.StoreTxn.Release()
		requireInt(t, res, want)
	}
}

// Every task running a program shares its call sites. Concurrent first uses
// agree on one site per slot, and concurrent calls of verbs whose code differs
// each get the program compiled from their own code.
func TestVerbCallSiteSharedAcrossGoroutines(t *testing.T) {
	c := compiler.New(map[string]int{})
	caller, diagnostics := c.CompileMOO([]string{"x:v(); return y:v();"})
	if len(diagnostics) != 0 {
		t.Fatalf("compile caller: %v", diagnostics)
	}
	var pcs []int
	for ip := range caller.Code {
		if caller.CallSites.Slot(ip) != nil {
			pcs = append(pcs, ip)
		}
	}
	if len(pcs) != 2 || caller.CallSites.Slot(pcs[0]) == caller.CallSites.Slot(pcs[1]) {
		t.Fatalf("same-name calls must have separate instruction slots: %v", pcs)
	}
	sources := make([][]string, 4)
	for i := range sources {
		sources[i] = []string{fmt.Sprintf("return %d;", i)}
	}

	var wg sync.WaitGroup
	sites := make([]*verbCallSite, 8)
	for g := range sites {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			site := callSiteAt(caller, pcs[0])
			sites[g] = site
			for i := 0; i < 200; i++ {
				code := sources[(g+i)%len(sources)]
				program, diagnostics := site.compile(c, code, sourcekey.Of(code))
				if len(diagnostics) != 0 || !slices.Equal(program.Source, code) {
					t.Errorf("goroutine %d call %d: source %v, want %v (%v)", g, i, program.Source, code, diagnostics)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	for g, site := range sites {
		if site == nil || site != sites[0] {
			t.Fatalf("goroutine %d got site %p, want %p", g, site, sites[0])
		}
	}
}

// A program from another compiler is never reused, even for the same source.
func TestVerbCallSiteProgramBelongsToItsCompiler(t *testing.T) {
	code := []string{"return 1;"}
	key := sourcekey.Of(code)
	site := &verbCallSite{}
	first, second := compiler.New(map[string]int{}), compiler.New(map[string]int{})
	p1, _ := site.compile(first, code, key)
	if again, _ := site.compile(first, code, key); again != p1 {
		t.Fatal("same compiler and key did not reuse the site's program")
	}
	if p2, _ := site.compile(second, code, key); p2 == p1 {
		t.Fatal("another compiler was handed the first compiler's program")
	}
}
