package format

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// saveReusing checkpoints s to path, reusing saved, and returns the file and
// how many objects were copied from the last checkpoint. Beginning and
// publishing refuse a damaged last checkpoint, so spoil changes it in between.
func saveReusing(t *testing.T, s *store.Store, path string, saved *SavedText, spoil ...func() (restore func())) ([]byte, int) {
	t.Helper()
	checkpoint, err := BeginCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = checkpoint.Close() }()
	if saved != nil {
		checkpoint.Reuse(saved)
	}
	restore := func() {}
	for _, do := range spoil {
		restore = do()
	}
	for _, step := range []func() error{
		func() error { return checkpoint.Capture(s, nil, nil, nil) },
		checkpoint.Serialize,
		func() error { restore(); return nil },
		checkpoint.Publish,
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	written, err := os.ReadFile(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	return written, checkpoint.reused
}

// changingWorld changes a store at random in every way a checkpoint can show.
type changingWorld struct {
	t      *testing.T
	s      *store.Store
	random *rand.Rand
	waifs  []types.Value
	done   map[string]int
}

func newChangingWorld(t *testing.T, seed uint64) *changingWorld {
	w := &changingWorld{t: t, s: store.NewStore(), random: rand.New(rand.NewPCG(seed, 1)), done: make(map[string]int)}
	tx := w.s.DirectTxn()
	for i := range 300 {
		var parents []types.ObjID
		if i > 0 {
			parents = []types.ObjID{types.ObjID(w.random.IntN(min(i, 12)))}
		}
		if _, code := tx.CreateObject(parents, 0); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	for _, name := range []string{"value", ":peer"} {
		if code := tx.DefineProperty(0, name, store.NewProperty(types.NewInt(0), 0, store.PropRead, false, true)); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	for range 10 {
		waif := types.NewWaif(0, 0)
		w.s.RegisterWaif(0, waif)
		w.waifs = append(w.waifs, waif)
	}
	for range 200 {
		w.change()
	}
	return w
}

func (w *changingWorld) object() types.ObjID { return types.ObjID(w.random.IntN(300)) }

func (w *changingWorld) value(tx *store.StoreTxn, depth int) types.Value {
	switch n := w.random.IntN(10); {
	case n == 0:
		return w.waifs[w.random.IntN(len(w.waifs))]
	case n == 1:
		if anon, code := tx.CreateObject([]types.ObjID{0}, 0, true); code == types.E_NONE {
			return types.NewAnon(anon)
		}
		return types.NewFloat(w.random.Float64())
	case n < 5 && depth < 3:
		items := make([]types.Value, w.random.IntN(4))
		for i := range items {
			items[i] = w.value(tx, depth+1)
		}
		return types.NewList(items)
	case n == 5 && depth < 3:
		return types.NewMap([][2]types.Value{{types.NewStr("key"), w.value(tx, depth+1)}, {types.NewInt(3), w.value(tx, depth+1)}})
	case n == 6:
		return types.NewStr(fmt.Sprintf("text %d", w.random.IntN(1000)))
	}
	return types.NewInt(w.random.Int64N(1000))
}

// change makes one change, in a transaction where the store offers one. A
// change the store refuses changes nothing.
func (w *changingWorld) change() {
	id, other := w.object(), w.object()
	name := fmt.Sprintf("p%d", w.random.IntN(6))
	kinds := []struct {
		name string
		do   func(tx *store.StoreTxn) types.ErrorCode
	}{
		{"value", func(tx *store.StoreTxn) types.ErrorCode { return tx.SetPropertyValue(id, "value", w.value(tx, 0)) }},
		{"other value", func(tx *store.StoreTxn) types.ErrorCode { return tx.SetPropertyValue(id, name, w.value(tx, 0)) }},
		{"clear", func(tx *store.StoreTxn) types.ErrorCode { return tx.ClearPropertyOverride(id, "value") }},
		{"define", func(tx *store.StoreTxn) types.ErrorCode {
			return tx.DefineProperty(id%20, name, store.NewProperty(w.value(tx, 0), 0, 0, false, true))
		}},
		{"undefine", func(tx *store.StoreTxn) types.ErrorCode { return tx.DeleteDefinedProperty(id%20, name) }},
		{"rename property", func(tx *store.StoreTxn) types.ErrorCode { return tx.RenameProperty(id%20, name, name+"x") }},
		{"property owner", func(tx *store.StoreTxn) types.ErrorCode { return tx.SetPropertyInfo(id, "value", &other, nil) }},
		{"name", func(tx *store.StoreTxn) types.ErrorCode { return tx.SetObjectName(id, name) }},
		{"owner", func(tx *store.StoreTxn) types.ErrorCode { return tx.SetObjectOwner(id, other) }},
		{"flag", func(tx *store.StoreTxn) types.ErrorCode {
			return tx.SetObjectFlag(id, store.FlagUser, w.random.IntN(2) == 0)
		}},
		{"move", func(tx *store.StoreTxn) types.ErrorCode { return tx.MoveObject(id, other, 0) }},
		{"create", func(tx *store.StoreTxn) types.ErrorCode {
			_, code := tx.CreateObject([]types.ObjID{other}, 0)
			return code
		}},
		{"recycle", func(tx *store.StoreTxn) types.ErrorCode {
			_, code := tx.RecycleObject(100 + id%200)
			return code
		}},
		{"waif", func(tx *store.StoreTxn) types.ErrorCode {
			return tx.SetWaifProperty(w.waifs[w.random.IntN(len(w.waifs))], "peer", w.value(tx, 0))
		}},
		{"verb code", func(tx *store.StoreTxn) types.ErrorCode {
			return tx.SetVerbCodeByIndex(id%20, 0, []string{"return " + name + ";"})
		}},
		{"parents", func(*store.StoreTxn) types.ErrorCode { return w.s.ChangeParents(id, []types.ObjID{other}) }},
		{"add verb", func(*store.StoreTxn) types.ErrorCode {
			_, code := w.s.AddVerb(id%20, store.NewVerb([]string{name}, 0, 0, store.VerbArgs{This: "none", Prep: "none", That: "none"}, nil))
			return code
		}},
		{"verb info", func(*store.StoreTxn) types.ErrorCode {
			return w.s.DirectTxn().SetVerbInfo(id%20, 0, other, 0, name+" other")
		}},
		{"verb args", func(*store.StoreTxn) types.ErrorCode {
			return w.s.DirectTxn().SetVerbArgs(id%20, 0, store.VerbArgs{This: "this", Prep: "none", That: "this"})
		}},
		{"delete verb", func(*store.StoreTxn) types.ErrorCode { return w.s.DeleteVerb(id%20, name) }},
		{"renumber", func(*store.StoreTxn) types.ErrorCode {
			if w.s.Renumber(100+id%200, 100+other%200) != nil {
				return types.E_INVARG
			}
			return types.E_NONE
		}},
	}
	kind := kinds[w.random.IntN(len(kinds))]
	tx := w.s.BeginRuntimeSnapshot(false)
	defer tx.Release()
	if kind.do(tx) == types.E_NONE && tx.Commit() == types.E_NONE {
		w.done[kind.name]++
	}
}

func TestReusingSavedTextWritesWhatAFullSaveWrites(t *testing.T) {
	made := make(map[string]int)
	reusedInAll := 0
	var mu sync.Mutex
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(6) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				reusedHere := 0
				w := newChangingWorld(t, seed)
				reusing, full := filepath.Join(t.TempDir(), "reusing.db"), filepath.Join(t.TempDir(), "full.db")
				var saved SavedText
				for round := range 40 {
					for range w.random.IntN(8) {
						w.change()
					}
					got, reused := saveReusing(t, w.s, reusing, &saved)
					want, _ := saveReusing(t, w.s, full, nil)
					if !bytes.Equal(got, want) {
						t.Fatalf("round %d: the save that reused %d objects differs from a full save", round, reused)
					}
					if round == 0 && reused != 0 {
						t.Fatalf("the first save reused %d objects", reused)
					}
					reusedHere += reused
				}
				mu.Lock()
				defer mu.Unlock()
				reusedInAll += reusedHere
				for kind, n := range w.done {
					made[kind] += n
				}
			})
		}
	})
	if reusedInAll < 6*39*50 {
		t.Errorf("only %d objects were reused", reusedInAll)
	}
	t.Logf("%d objects reused; changes made: %v", reusedInAll, made)
	if len(made) != 21 {
		t.Errorf("%d of 21 kinds of change succeeded", len(made))
	}
}

func TestSavedTextIsNotReusedFromAnotherOrDamagedFile(t *testing.T) {
	for _, test := range []struct {
		name   string
		spoil  func(t *testing.T, path string) (restore func())
		reuses bool
	}{
		{"untouched", func(*testing.T, string) func() { return func() {} }, true},
		{"missing", func(t *testing.T, path string) func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return func() {}
		}, false},
		{"replaced by a copy", func(t *testing.T, path string) func() {
			text, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// Written beside the original, which keeps its inode until the
			// rename. A copy made after a removal can get the same inode and time.
			if err := os.WriteFile(path+".copy", text, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".copy", path); err != nil {
				t.Fatal(err)
			}
			return func() {}
		}, false},
		{"damaged, with its size and time kept", func(t *testing.T, path string) func() {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			text, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			damaged := bytes.Clone(text)
			for at := len(text) / 8; at < len(text); at += len(text) / 8 {
				damaged[at] ^= 1
			}
			write := func(text []byte) {
				file, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.WriteAt(text, 0); err != nil {
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			}
			write(damaged)
			return func() { write(text) }
		}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newChangingWorld(t, 9)
			path := filepath.Join(t.TempDir(), "world.db")
			var saved SavedText
			want, _ := saveReusing(t, w.s, path, &saved)
			got, reused := saveReusing(t, w.s, path, &saved, func() func() { return test.spoil(t, path+".new") })
			if !bytes.Equal(got, want) {
				t.Error("the second save of an unchanged world differs from the first")
			}
			if (reused > 0) != test.reuses {
				t.Errorf("%d objects reused", reused)
			}
		})
	}
}
