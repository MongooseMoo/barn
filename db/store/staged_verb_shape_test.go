package store

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Random verb edits staged in one transaction read back at once, and publish,
// exactly as the same edits made one at a time on the live store.
func TestStagedVerbEditsMatchImmediateEdits(t *testing.T) {
	r := rand.New(rand.NewSource(2783))
	for round := range 150 {
		staged, live := newVerbArgsPublicationStore(t, 3, 1), newVerbArgsPublicationStore(t, 3, 1)
		tx := staged.BeginSnapshot(0)
		before := verbListViews(t, staged.DirectTxn(), 0)
		count := 3
		for step := range 1 + r.Intn(12) {
			name := fmt.Sprintf("n%d  m%d*x", step, step)
			index := r.Intn(count + 1) // one past the end is an error for an edit
			op := r.Intn(5)
			apply := func(on *StoreTxn) types.ErrorCode {
				switch op {
				case 0:
					at, ec := on.AddVerb(0, NewVerbWithNamesString(name, 0, VerbRead|VerbExecute, publicationArgsA, nil))
					if at != count+1 {
						t.Fatalf("round %d: added at %d, want %d", round, at, count+1)
					}
					return ec
				case 1:
					return on.SetVerbInfo(0, index, 0, VerbExecute, name)
				case 2:
					return on.SetVerbArgs(0, index, publicationArgsB)
				case 3:
					return on.SetVerbCodeByIndex(0, index, []string{fmt.Sprintf("return %d;", step)})
				default:
					resolved, ec := on.ResolveVerbByIndex(0, index)
					if ec != types.E_NONE {
						return ec
					}
					return on.DeleteResolvedVerb(resolved)
				}
			}
			got, want := apply(tx), apply(live.DirectTxn())
			if got != want {
				t.Fatalf("round %d op %d: staged = %s, immediate = %s", round, op, got, want)
			}
			if want == types.E_NONE && op == 0 {
				count++
			} else if want == types.E_NONE && op == 4 {
				count--
			}
			if got, want := verbListViews(t, tx, 0), verbListViews(t, live.DirectTxn(), 0); !reflect.DeepEqual(got, want) {
				t.Fatalf("round %d op %d: transaction sees\n%v\nwant\n%v", round, op, got, want)
			}
			if got := verbListViews(t, staged.DirectTxn(), 0); !reflect.DeepEqual(got, before) {
				t.Fatalf("round %d op %d: an uncommitted edit is visible", round, op)
			}
		}
		if ec := tx.Commit(); ec != types.E_NONE {
			t.Fatalf("round %d: commit = %s", round, ec)
		}
		tx.Release()
		if got, want := verbListViews(t, staged.DirectTxn(), 0), verbListViews(t, live.DirectTxn(), 0); !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: published\n%v\nwant\n%v", round, got, want)
		}
	}
}

// verbListViews describes objID's verbs in order, and what its index finds for
// every alias.
func verbListViews(t *testing.T, tx *StoreTxn, objID types.ObjID) []string {
	t.Helper()
	names, ec := tx.VerbNames(objID)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	var views []string
	for i := range names {
		v, ec := tx.VerbByIndex(objID, i)
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		views = append(views, fmt.Sprintf("%q %v %v %v %q", v.NamesString, v.Owner, v.Perms, v.ArgSpec, v.Code))
		for _, alias := range v.Names {
			found, _, err := tx.FindVerb(objID, strings.ReplaceAll(alias, "*", ""))
			views = append(views, fmt.Sprintf("  %s: %q %v", alias, found.NamesString, err))
		}
	}
	return views
}

// Two tasks that add a verb to one object cannot both get the same position:
// the second to commit loses and can run again. An edit of another object's
// verbs does not get in the way.
func TestStagedVerbAddConflicts(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*StoreTxn) types.ErrorCode
		lost bool
	}{
		{"add", func(tx *StoreTxn) types.ErrorCode {
			_, ec := tx.AddVerb(0, NewVerb([]string{"theirs"}, 0, VerbRead, publicationArgsA, nil))
			return ec
		}, true},
		{"info", func(tx *StoreTxn) types.ErrorCode { return tx.SetVerbInfo(0, 0, 0, VerbRead, "theirs") }, true},
		{"args", func(tx *StoreTxn) types.ErrorCode { return tx.SetVerbArgs(0, 0, publicationArgsB) }, true},
		{"elsewhere", func(tx *StoreTxn) types.ErrorCode {
			_, ec := tx.AddVerb(1, NewVerb([]string{"theirs"}, 0, VerbRead, publicationArgsA, nil))
			return ec
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newVerbArgsPublicationStore(t, 1, 1)
			if err := s.Add(NewObject(1, 0)); err != nil {
				t.Fatal(err)
			}
			mine, theirs := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer mine.Release()
			defer theirs.Release()
			if _, ec := mine.AddVerb(0, NewVerb([]string{"mine"}, 0, VerbRead, publicationArgsA, nil)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := tc.edit(theirs); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := theirs.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			ec := mine.Commit()
			if lost := ec != types.E_NONE && mine.ValidationFailed(); lost != tc.lost {
				t.Fatalf("commit = %s, lost = %v, want lost %v", ec, lost, tc.lost)
			}
		})
	}
}
