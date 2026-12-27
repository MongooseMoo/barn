package vm

import (
	"fmt"
	"math/rand/v2"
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
	runOn(t, s, tx, `#0.empty=[1->[1->1,2->2],2->[1->1],3->5]; w=#0.self; w.data=#0.empty; #0.notmap=1; #0.m=[];`)
	return s
}

// mapPairProgram returns random statements on the two maps. What each read
// returns goes into a list the program stores last, so a stale read shows.
func mapPairProgram(r *rand.Rand, reads bool) string {
	var b strings.Builder
	b.WriteString("w=#0.self; s={}; ")
	for range 1 + r.IntN(5) {
		p := []string{"#0.empty", "w.data"}[r.IntN(2)]
		k, f, v := 1+r.IntN(4), 1+r.IntN(3), r.IntN(3)
		kinds := 12
		if !reads {
			kinds = 5
		}
		switch r.IntN(kinds) {
		case 0, 1:
			fmt.Fprintf(&b, "if (`typeof(%s[%d]) ! E_RANGE => 0' == MAP) %s[%d][%d]=%d; endif ", p, k, p, k, f, v)
		case 2:
			fmt.Fprintf(&b, "%s[%d]=[%d->%d]; ", p, k, f, v)
		case 3:
			fmt.Fprintf(&b, "%s[%d]=%d; ", p, k, v)
		case 4:
			fmt.Fprintf(&b, "if (maphaskey(%s,%d)) %s=mapdelete(%s,%d); endif ", p, k, p, p, k)
		case 5, 6:
			fmt.Fprintf(&b, "s={@s,`%s[%d][%d] ! E_RANGE, E_TYPE => -1'}; ", p, k, f)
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
	if reads {
		b.WriteString("#0.lst=s;")
	} else {
		fmt.Fprintf(&b, "#0.notmap=%d;", r.IntN(9))
	}
	return b.String()
}

// Two overlapping tasks that both commit leave what running them one after the
// other, in commit order, leaves.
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
	for seed := range uint64(600) {
		r := rand.New(rand.NewPCG(seed, 7))
		first, second := mapPairProgram(r, false), mapPairProgram(r, true)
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
		serial := mapPairStore(t)
		for _, src := range []string{first, second} {
			tx := serial.BeginSnapshot(0)
			runOn(t, serial, tx, src)
			if ec := tx.Commit(); ec != types.E_NONE {
				t.Fatalf("seed %d: serial commit %v", seed, ec)
			}
			tx.Release()
		}
		if want := state(serial); got != want {
			t.Errorf("seed %d\nfirst  %s\nsecond %s\n got %s\nwant %s", seed, first, second, got, want)
		}
	}
	if committed < 200 {
		t.Fatalf("only %d pairs committed", committed)
	}
	t.Logf("%d of 600 pairs committed", committed)
}
