package vm

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// mapPairStore holds one map of maps in a property and the same in a WAIF.
func mapPairStore(t *testing.T) *dbstore.Store {
	t.Helper()
	s := maphaskeyEquivalenceStore(t)
	tx, w := s.DirectTxn(), types.NewWaif(0, 0)
	if ec := tx.DefineProperty(0, ":data", dbstore.NewProperty(types.NewMap(nil), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.SetWaifProperty(w, "data", types.NewMap(nil)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.SetPropertyValue(0, "self", w); ec != types.E_NONE {
		t.Fatal(ec)
	}
	runOn(t, s, tx, `#0.empty=[1->[1->1,2->2],2->[1->1],3->[2->5]]; w=#0.self; w.data=#0.empty; #0.notmap=1; #0.m=[];`)
	return s
}

// mapPairProgram returns random statements on the two maps. What each read
// returns goes into a list the program stores last. Both tasks of a pair do so:
// with one reader, a stale read only looks like that task having run first.
func mapPairProgram(r *rand.Rand, result string) string {
	var b strings.Builder
	b.WriteString("w=#0.self; s={}; ")
	p := []string{"#0.empty", "w.data"}[r.IntN(2)]
	for range 1 + r.IntN(5) {
		// Mostly the same map and entry, so that the statements meet.
		if r.IntN(6) == 0 {
			p = []string{"#0.empty", "w.data"}[r.IntN(2)]
		}
		k, f, v := 1+r.IntN(1+r.IntN(4)), 1+r.IntN(3), r.IntN(9)
		switch r.IntN(12) {
		case 0, 1, 3:
			fmt.Fprintf(&b, "if (maphaskey(%s,%d)) %s[%d][%d]=%d; endif ", p, k, p, k, f, v)
		case 2:
			fmt.Fprintf(&b, "%s[%d]=[%d->%d]; ", p, k, f, v)
		case 4:
			fmt.Fprintf(&b, "if (maphaskey(%s,%d)) %s=mapdelete(%s,%d); endif ", p, k, p, p, k)
		case 5, 6:
			fmt.Fprintf(&b, "s={@s,`%s[%d][%d] ! E_RANGE => -1'}; ", p, k, f)
		case 7:
			fmt.Fprintf(&b, "s={@s,maphaskey(%s,%d) ? %s[%d] | -2}; ", p, k, p, k)
		case 8:
			fmt.Fprintf(&b, "s={@s,maphaskey(%s,%d)}; ", p, k)
		case 9:
			fmt.Fprintf(&b, "s={@s,%s ? 1 | 0,typeof(%s),length(%s)>2}; ", p, p, p)
		case 10:
			fmt.Fprintf(&b, "s={@s,!%s,`!%s[%d] ! E_RANGE => -3'}; ", p, p, k)
		case 11:
			fmt.Fprintf(&b, "m=%s; s={@s,maphaskey(m,%d) ? m[%d] | -4}; ", p, k, k)
		}
	}
	return b.String() + "#0." + result + "=s;"
}

// Two overlapping tasks that both commit leave what running them one after the
// other leaves, in one order or the other.
func TestMapPairsMatchOneAfterTheOther(t *testing.T) {
	const check = `toliteral({#0.empty,#0.self.data,#0.lst,#0.notmap})`
	state := func(s *dbstore.Store) string {
		runOn(t, s, s.DirectTxn(), "#0.lst="+check+";")
		view, ec := s.DirectTxn().FindProperty(0, "lst")
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		return view.Value.String()
	}
	committed := 0
	for seed := uint64(2000); seed < 2400; seed++ { // 2293 needs the original entry after a write inside it
		r := rand.New(rand.NewPCG(seed, 7))
		first, second := mapPairProgram(r, "notmap"), mapPairProgram(r, "lst")
		s := mapPairStore(t)
		a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
		runOn(t, s, a, second)
		runOn(t, s, b, first)
		if ec := b.Commit(); ec != types.E_NONE {
			t.Fatalf("seed %d: first commit %v", seed, ec)
		}
		ec := a.Commit()
		a.Release()
		b.Release()
		if ec != types.E_NONE {
			continue
		}
		committed++
		got := state(s)
		var want []string
		for _, order := range [][2]string{{first, second}, {second, first}} {
			serial := mapPairStore(t)
			for _, src := range order {
				tx := serial.BeginSnapshot(0)
				runOn(t, serial, tx, src)
				if ec := tx.Commit(); ec != types.E_NONE {
					t.Fatalf("seed %d: serial commit %v", seed, ec)
				}
				tx.Release()
			}
			want = append(want, state(serial))
		}
		// The second may count as having run at its snapshot, before the first.
		if !slices.Contains(want, got) {
			t.Errorf("seed %d\nfirst  %s\nsecond %s\n got %s\nwant %s\n  or %s", seed, first, second, got, want[0], want[1])
		}
	}
	if committed < 150 {
		t.Fatalf("only %d pairs committed", committed)
	}
	t.Logf("%d of 400 pairs committed", committed)
}
