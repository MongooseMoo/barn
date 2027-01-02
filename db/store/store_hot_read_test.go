package store

import (
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// hotReadFixture returns a store with a hot counter and a note on one object
// and a plain property on another.
func hotReadFixture(t *testing.T) (s *Store, counter, other types.ObjID) {
	t.Helper()
	s, ids := immutFixture(t, 2)
	counter, other = ids[0], ids[1]
	for _, def := range []struct {
		obj   types.ObjID
		name  string
		value types.Value
	}{
		{counter, "handle", types.NewInt(0)},
		{counter, "note", types.NewStr("")},
		{other, "plain", types.NewInt(0)},
	} {
		if ec := s.DirectTxn().DefineProperty(def.obj, def.name, NewProperty(def.value, 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
			t.Fatalf("DefineProperty %s: %v", def.name, ec)
		}
	}
	s.MarkHotProperty(counter, "handle")
	return s, counter, other
}

// commitValue sets objID.name in a transaction of its own.
func commitValue(t *testing.T, s *Store, objID types.ObjID, name string, value types.Value) {
	t.Helper()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetPropertyValue(objID, name, value); ec != types.E_NONE {
		t.Fatalf("SetPropertyValue #%d.%s: %v", objID, name, ec)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatalf("Commit #%d.%s: %v", objID, name, ec)
	}
}

func liveInt(t *testing.T, s *Store, objID types.ObjID, name string) int64 {
	t.Helper()
	view, ec := s.DirectTxn().FindProperty(objID, name)
	if ec != types.E_NONE {
		t.Fatalf("FindProperty #%d.%s: %v", objID, name, ec)
	}
	return view.Value.Int()
}

// A task whose snapshot predates a commit to a hot counter reads the counter at
// the current clock, keeps what it had read and staged, and commits first time.
func TestStaleHotReadRenewsTheTransaction(t *testing.T) {
	s, counter, other := hotReadFixture(t)

	tx := s.BeginSnapshot(0)
	if _, ec := tx.FindProperty(other, "plain"); ec != types.E_NONE {
		t.Fatalf("prefix read: %v", ec)
	}
	if ec := tx.SetPropertyValue(counter, "note", types.NewStr("mine")); ec != types.E_NONE {
		t.Fatalf("prefix write: %v", ec)
	}
	commitValue(t, s, counter, "handle", types.NewInt(7))

	view, ec, next := tx.FindPropertyRenewing(counter, "handle")
	if ec != types.E_NONE {
		t.Fatalf("FindPropertyRenewing: %v", ec)
	}
	defer next.Release()
	if next == tx {
		t.Fatalf("stale hot read did not renew the transaction")
	}
	if got := view.Value.Int(); got != 7 {
		t.Fatalf("hot read after renewal = %d, want the committed 7", got)
	}
	if _, read := next.propertyReads.get(propertyReadKey{objID: other, name: "plain"}); !read {
		t.Fatalf("renewal dropped the prefix read")
	}
	if note, ec := next.FindProperty(counter, "note"); ec != types.E_NONE || note.Value.Str() != "mine" {
		t.Fatalf("renewal lost the staged write: %v %v", note.Value, ec)
	}
	if ec := next.SetPropertyValue(counter, "handle", types.NewInt(8)); ec != types.E_NONE {
		t.Fatalf("increment: %v", ec)
	}
	if ec := next.Commit(); ec != types.E_NONE {
		t.Fatalf("renewed transaction lost its commit: %v", ec)
	}
	if got := liveInt(t, s, counter, "handle"); got != 8 {
		t.Fatalf("live handle = %d, want 8", got)
	}
	if renewed, refused, declined := s.HotReadStats(); renewed != 1 || refused != 0 || declined != 0 {
		t.Fatalf("stats renewed=%d refused=%d declined=%d, want 1 0 0", renewed, refused, declined)
	}
}

// A current hot read, and a stale read of a property that is not hot, leave the
// transaction alone.
func TestHotRenewalPreservesMeasuredWaifCollection(t *testing.T) {
	s, counter, _ := hotReadFixture(t)
	if ec := s.DirectTxn().DefineProperty(counter, ":n", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	w := types.NewWaif(counter, 0).SetProperty("n", types.NewInt(5))
	list := types.NewSingletonList(w)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetWaifProperty(w, "n", types.NewStr("hello")); ec != types.E_NONE {
		t.Fatal(ec)
	}
	size := tx.ValueBytes(list)
	if size != 126 {
		t.Fatalf("first size = %d, want 126", size)
	}
	if ec := tx.SetWaifProperty(w, "n", types.NewInt(5)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	commitValue(t, s, counter, "handle", types.NewInt(7))
	_, ec, next := tx.FindPropertyRenewing(counter, "handle")
	if ec != types.E_NONE || next == tx {
		t.Fatalf("hot read did not renew the transaction: %v", ec)
	}
	defer next.Release()
	if got := next.ValueBytes(list); got != size {
		t.Fatalf("renewed alias size = %d, want first size %d", got, size)
	}
	if got := next.ValueBytes(types.NewSingletonList(w)); got != 120 {
		t.Fatalf("new alias size = %d, want current size 120", got)
	}
}

func TestHotRenewalRebuildsWaifClassCacheAndValidatesDependencies(t *testing.T) {
	for _, tc := range []struct {
		name             string
		changeDefinition bool
	}{{"unchanged definitions", false}, {"inherited definition changes", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s, counter, _ := hotReadFixture(t)
			class := mustCreate(t, s.DirectTxn(), counter, false)
			mustDefine(t, s.DirectTxn(), counter, ":slot", 0)
			w := types.NewWaif(class, 0)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if classID, ec := tx.SyncWaifProperties(w); ec != types.E_NONE || classID != class {
				t.Fatalf("initial WAIF class = %d, %v", classID, ec)
			}
			cached := tx.meta.waifClasses[class]
			if cached == nil {
				t.Fatal("initial WAIF read did not warm the class cache")
			}
			if tc.changeDefinition {
				mustDefine(t, s.DirectTxn(), counter, ":later", 0)
			}
			commitValue(t, s, counter, "handle", types.NewInt(7))
			_, ec, next := tx.FindPropertyRenewing(counter, "handle")
			if next != tx {
				defer next.Release()
			}
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			if tc.changeDefinition {
				if next != tx {
					t.Fatal("renewal discarded the inherited definition dependency")
				}
				return
			}
			if next == tx {
				t.Fatal("unrelated hot-property update refused renewal")
			}
			if next.waifs[w.WaifIdentity()].checkedClass != nil {
				t.Fatal("renewal kept the old WAIF class resolution")
			}
			if next.ensureMeta().waifClasses[class] != nil {
				t.Fatal("renewal kept the old WAIF class resolution")
			}
			_, code := next.SyncWaifProperties(w)
			if next.meta.waifClasses[class] == nil || code != types.E_NONE {
				t.Fatalf("renewed WAIF did not rebuild its class resolution: %v", code)
			}
		})
	}
}

func TestHotReadRenewsOnlyWhenHotAndStale(t *testing.T) {
	s, counter, other := hotReadFixture(t)

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, _, next := tx.FindPropertyRenewing(counter, "handle"); next != tx {
		t.Fatalf("a current hot read renewed the transaction")
	}

	cold := s.BeginSnapshot(0)
	defer cold.Release()
	commitValue(t, s, other, "plain", types.NewInt(1))
	view, ec, next := cold.FindPropertyRenewing(other, "plain")
	if ec != types.E_NONE || next != cold {
		t.Fatalf("a stale read of a cold property renewed the transaction (ec=%v)", ec)
	}
	if got := view.Value.Int(); got != 0 {
		t.Fatalf("cold read = %d, want the snapshot's 0", got)
	}
}

// When something the task already read has changed too, the task cannot be
// moved: it keeps its snapshot and loses at commit as it always did.
func TestStaleHotReadIsRefusedWhenAnEarlierReadIsStale(t *testing.T) {
	s, counter, other := hotReadFixture(t)

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, ec := tx.FindProperty(other, "plain"); ec != types.E_NONE {
		t.Fatalf("prefix read: %v", ec)
	}
	commitValue(t, s, other, "plain", types.NewInt(1))
	commitValue(t, s, counter, "handle", types.NewInt(7))

	view, ec, next := tx.FindPropertyRenewing(counter, "handle")
	if ec != types.E_NONE || next != tx {
		t.Fatalf("renewed past a stale earlier read (ec=%v)", ec)
	}
	if got := view.Value.Int(); got != 0 {
		t.Fatalf("refused renewal read %d, want the snapshot's 0", got)
	}
	if ec := tx.SetPropertyValue(counter, "handle", types.NewInt(1)); ec != types.E_NONE {
		t.Fatalf("increment: %v", ec)
	}
	if ec := tx.Commit(); ec == types.E_NONE || !tx.ValidationFailed() {
		t.Fatalf("stale transaction committed: %v", ec)
	}
	if _, refused, _ := s.HotReadStats(); refused != 1 {
		t.Fatalf("refusals = %d, want 1", refused)
	}
}

// Staged work that re-staging property values cannot reproduce keeps the task
// on the transaction it has.
func TestStaleHotReadKeepsATransactionItCannotRestage(t *testing.T) {
	stagings := map[string]func(t *testing.T, tx *StoreTxn, counter types.ObjID){
		"created object": func(t *testing.T, tx *StoreTxn, _ types.ObjID) {
			if _, ec := tx.CreateObject(nil, 0); ec != types.E_NONE {
				t.Fatalf("CreateObject: %v", ec)
			}
		},
		"property permissions": func(t *testing.T, tx *StoreTxn, counter types.ObjID) {
			perms := PropRead
			if ec := tx.SetPropertyInfo(counter, "note", nil, &perms); ec != types.E_NONE {
				t.Fatalf("SetPropertyInfo: %v", ec)
			}
		},
	}
	for name, stage := range stagings {
		t.Run(name, func(t *testing.T) {
			s, counter, _ := hotReadFixture(t)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			stage(t, tx, counter)
			commitValue(t, s, counter, "handle", types.NewInt(7))

			view, ec, next := tx.FindPropertyRenewing(counter, "handle")
			if ec != types.E_NONE || next != tx {
				t.Fatalf("renewed a transaction whose staging cannot be reproduced (ec=%v)", ec)
			}
			if got := view.Value.Int(); got != 0 {
				t.Fatalf("read %d, want the snapshot's 0", got)
			}
			if renewed, _, _ := s.HotReadStats(); renewed != 0 {
				t.Fatalf("renewals = %d, want 0", renewed)
			}
		})
	}
}

// Tasks that each read a hot counter after other work, add one and commit --
// retrying a lost commit from the top -- hand out every value exactly once.
func TestConcurrentHotCounterIncrementsAreSerial(t *testing.T) {
	s, counter, other := hotReadFixture(t)
	const workers, perWorker = 8, 50

	var mu sync.Mutex
	var handed []int64
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWorker {
				for {
					tx := s.BeginSnapshot(0)
					if _, ec := tx.FindProperty(other, "plain"); ec != types.E_NONE {
						t.Errorf("prefix read: %v", ec)
					}
					view, ec, tx := tx.FindPropertyRenewing(counter, "handle")
					if ec != types.E_NONE {
						t.Errorf("hot read: %v", ec)
					}
					value := view.Value.Int() + 1
					if ec := tx.SetPropertyValue(counter, "handle", types.NewInt(value)); ec != types.E_NONE {
						t.Errorf("increment: %v", ec)
					}
					ec = tx.Commit()
					lost := tx.ValidationFailed()
					tx.Release()
					if ec == types.E_NONE {
						mu.Lock()
						handed = append(handed, value)
						mu.Unlock()
						break
					}
					if !lost {
						t.Errorf("commit: %v", ec)
						return
					}
				}
			}
		}()
	}
	wg.Wait()

	slices.Sort(handed)
	for i, value := range handed {
		if value != int64(i+1) {
			t.Fatalf("handed out %v...: position %d holds %d", handed[:min(len(handed), i+2)], i, value)
		}
	}
	if len(handed) != workers*perWorker || liveInt(t, s, counter, "handle") != workers*perWorker {
		t.Fatalf("handed out %d values, live handle %d, want %d", len(handed), liveInt(t, s, counter, "handle"), workers*perWorker)
	}
}

// A property stops being hot once it stops losing validations.
func TestHotPropertyCoolsWhenItStopsConflicting(t *testing.T) {
	s, counter, other := hotReadFixture(t)
	hot := propertyReadKey{objID: counter, name: "handle"}
	if _, ok := s.hotPropertySet()[hot]; !ok {
		t.Fatalf("marked property is not hot")
	}
	for range 4 * hotPropertyDecayEvery {
		s.noteHotProperty(propertyReadKey{objID: other, name: "plain"})
	}
	if _, ok := s.hotPropertySet()[hot]; ok {
		t.Fatalf("property is still hot after %d validations lost elsewhere", 4*hotPropertyDecayEvery)
	}
}

// hotMapStore is mapKeyStore with a hot counter #0.handle beside the map #0.m.
func hotMapStore(t *testing.T, pairs ...[2]types.Value) *Store {
	t.Helper()
	s := mapKeyStore(t, pairs...)
	if ec := s.DirectTxn().DefineProperty(0, "handle", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	s.MarkHotProperty(0, "handle")
	return s
}

// commitKeyed runs #0.m[key] = value in a transaction of its own.
func commitKeyed(t *testing.T, s *Store, key string, value int64) {
	t.Helper()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	keyedWrite(t, tx, key, value)
	mustCommit(t, tx)
}

// renewAtHotRead commits a new #0.handle, so tx's next read of it is stale, and
// returns the transaction that read uses.
func renewAtHotRead(t *testing.T, s *Store, tx *StoreTxn) *StoreTxn {
	t.Helper()
	commitValue(t, s, 0, "handle", types.NewInt(liveInt(t, s, 0, "handle")+1))
	_, ec, next := tx.FindPropertyRenewing(0, "handle")
	if ec != types.E_NONE {
		t.Fatalf("FindPropertyRenewing: %v", ec)
	}
	return next
}

// A keyed read whose entry is unchanged is carried by renewal as the keyed
// dependency it is, not as a whole read of the map.
func TestRenewalCarriesAnUnchangedKeyedRead(t *testing.T) {
	s := hotMapStore(t, kv("a", 1), kv("b", 1))
	tx := s.BeginSnapshot(0)
	if v, _ := keyedRead(t, tx, "a"); v.Int() != 1 {
		t.Fatalf("keyed read = %v", v)
	}
	commitKeyed(t, s, "b", 2)
	next := renewAtHotRead(t, s, tx)
	defer next.Release()
	if next == tx {
		t.Fatalf("a transaction with an unchanged keyed read was not renewed")
	}
	if _, whole := next.propertyReads.get(propertyReadKey{objID: 0, name: "m"}); whole {
		t.Fatalf("renewal recorded a whole read of the keyed slot")
	}
	commitKeyed(t, s, "b", 3)
	mustCommit(t, next)
}

// After renewal a keyed read of an entry that changed before the renewal is a
// dependency on the value the renewed transaction sees.
func TestRenewalKeepsDependenciesOnEntriesReadAfterIt(t *testing.T) {
	s := hotMapStore(t, kv("a", 1), kv("b", 1))
	tx := s.BeginSnapshot(0)
	keyedRead(t, tx, "a")
	commitKeyed(t, s, "b", 2)
	next := renewAtHotRead(t, s, tx)
	defer next.Release()
	if next == tx {
		t.Fatalf("not renewed")
	}
	b, _ := keyedRead(t, next, "b")
	if b.Int() != 2 {
		t.Fatalf("m[\"b\"] after renewal = %v, want 2", b)
	}
	if ec := next.SetPropertyValue(0, "handle", b); ec != types.E_NONE {
		t.Fatal(ec)
	}
	commitKeyed(t, s, "b", 3)
	mustLose(t, next, ConflictMapKey)
}

// A keyed read whose entry changed before renewal refuses the renewal.
func TestRenewalIsRefusedWhenAKeyedReadIsStale(t *testing.T) {
	s := hotMapStore(t, kv("a", 1))
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	keyedRead(t, tx, "a")
	commitKeyed(t, s, "a", 2)
	if next := renewAtHotRead(t, s, tx); next != tx {
		next.Release()
		t.Fatalf("renewed past a stale keyed read")
	}
	if _, refused, _ := s.HotReadStats(); refused != 1 {
		t.Fatalf("refusals = %d, want 1", refused)
	}
}

// A keyed write is carried as a keyed write: entries other transactions commit
// before and after the renewal survive its commit.
func TestRenewalCarriesAKeyedWrite(t *testing.T) {
	s := hotMapStore(t, kv("a", 1), kv("b", 1), kv("c", 1))
	tx := s.BeginSnapshot(0)
	keyedWrite(t, tx, "a", 10)
	commitKeyed(t, s, "b", 20)
	next := renewAtHotRead(t, s, tx)
	defer next.Release()
	if next == tx {
		t.Fatalf("a transaction with a keyed write was not renewed")
	}
	if _, whole := next.propertyReads.get(propertyReadKey{objID: 0, name: "m"}); whole {
		t.Fatalf("renewal recorded a whole read of the keyed slot")
	}
	commitKeyed(t, s, "c", 30)
	mustCommit(t, next)
	for key, want := range map[string]int64{"a": 10, "b": 20, "c": 30} {
		if got, ok := liveEntry(t, s, key); !ok || got != want {
			t.Fatalf("live m[%q] = %d (present %v), want %d", key, got, ok, want)
		}
	}
}

// A keyed assignment between its base fetch and its writeback refuses renewal:
// the writeback would build on the old base as a whole write.
func TestRenewalIsRefusedWithAPendingKeyedBase(t *testing.T) {
	s := hotMapStore(t, kv("a", 1))
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, keyed, ec := tx.MapPropertyForKey(0, "m", true); ec != types.E_NONE || !keyed {
		t.Fatalf("base fetch keyed=%v ec=%v", keyed, ec)
	}
	if next := renewAtHotRead(t, s, tx); next != tx {
		next.Release()
		t.Fatalf("renewed with a keyed assignment in flight")
	}
	if _, refused, _ := s.HotReadStats(); refused != 1 {
		t.Fatalf("refusals = %d, want 1", refused)
	}
}

// renewAtCurrentClock must decide what happens to every piece of transaction
// state. A field added to StoreTxn fails this test until it is listed here with
// what renewal does about it -- and until renewAtCurrentClock does that.
func TestRenewalAccountsForEveryTxnField(t *testing.T) {
	const (
		carried  = "copied to the renewed transaction"
		restaged = "rebuilt by re-staging the property values"
		declines = "renewal is declined or refused unless it is empty"
		fresh    = "belongs to the snapshot; the renewed transaction has its own"
	)
	checkStruct := func(structName string, typ reflect.Type, disposition map[string]string) {
		fields := reflect.VisibleFields(typ)
		seen := make(map[string]bool, len(fields))
		for _, field := range fields {
			name := field.Name
			seen[name] = true
			if disposition[name] == "" {
				t.Errorf("%s.%s: renewAtCurrentClock has no stated disposition for this field", structName, name)
			}
		}
		for name := range disposition {
			if !seen[name] {
				t.Errorf("%s.%s is listed here but no longer exists", structName, name)
			}
		}
	}
	checkStruct("StoreTxn", reflect.TypeFor[StoreTxn](), map[string]string{
		"objectReadSet": carried, // Its promoted dependency maps are accounted for individually below.
		"readTS":        fresh, "store": fresh, "released": fresh, "locked": fresh, "pin": fresh,
		"slot":         fresh,                                   // The original slice retains ownership of its pooled storage.
		"readOnlyMode": declines, "readOnlyEscalated": declines, // Hot reads require complete tracking.
		"ioPrefix": fresh, // Set only at commit. No renewal within a prefix commit.
		"objects":  restaged, "owned": restaged, "propertyWrites": restaged,
		"lastPropWrite": fresh, // Rebuilt or left empty after re-staging.
		"scalarReads":   carried, "relationshipReads": carried, "parentsReads": carried, "childrenReads": carried, "propertyReads": carried,
		"locationReads": carried, "existenceReads": carried, "accessReads": carried,
		"propertyScans": carried, "propertyShapeScans": carried, "verbReads": carried,
		"verbScans": carried, "externalRead": carried, "waifs": carried, "usedVerbMemo": carried,
		"verbMemoDisabled": carried, "usedPropMemo": carried, "propMemoDisabled": carried,
		"overlapsHold": carried, "slotSources": carried,
		"direct": declines, "gateExempt": declines, "validationFail": declines, "privateVerbShape": declines,
		"terminalErr": declines, "liveMutated": declines, "maxObjID": declines, "highWaterID": declines, "mapKeys": carried,
		"verbResolve": fresh, "verbResolveGen": fresh, "verbSites": fresh, "propResolve": fresh,
		"seenValid": fresh, "lastFlags": fresh, // Cached pointers belong to the original snapshot.
		"lastAncestors": fresh, "ancestry": fresh, // Only the parent read dependencies carry over.
		"trackNewReads": fresh, "carriedReads": carried, "lossCounted": fresh, "sampleReadClocks": fresh,
		"readPlayers":   carried,  // Renewal is declined when players() changed after either clock.
		"walk":          fresh,    // Every field of txnWalkScratch is accounted for below.
		"staged":        declines, // Every field of txnStagedWrites is accounted for below.
		"meta":          carried,  // Every field of txnMeta is accounted for individually below.
		"commitControl": carried,
		"taskReads":     carried, "taskWrites": declines, "taskStates": declines, "recycled": declines,
		"diag": carried,
	})
	checkStruct("txnWalkScratch", reflect.TypeFor[txnWalkScratch](), map[string]string{
		"verb": fresh, "prop": fresh, "descendants": fresh,
	})
	checkStruct("txnStagedWrites", reflect.TypeFor[txnStagedWrites](), map[string]string{
		"scalarWrites": declines, "relationshipWrites": declines, "propertyDefines": declines,
		"propertyDefinitionDeletes": declines, "propertyRenames": declines, "propertyDeletes": declines,
		"verbWrites": declines, "verbEdits": declines, "verbShape": declines, "createdObjects": declines, "createdOver": declines,
		"recycleWrites": declines, "reseeded": declines, "createdWaifs": declines,
		"lastMoves": fresh, // A memo of built last_move maps, not staged state; the renewed transaction starts its own.
	})
	checkStruct("txnMeta", reflect.TypeFor[txnMeta](), map[string]string{
		"recycledReads":      declines,
		"directoryScans":     declines,
		"playersReadThrough": fresh, // Renewal is declined when players() changed after either clock.
		"exclusiveGrant":     declines, "grantSeq": declines,
		"gateWait": carried, "commitContext": carried,
		"externalEpoch": carried, "holdClock": carried,
		"objectBytes":  fresh, // The read dependencies carry, but the memo belongs to its original image.
		"verbMemoHits": carried, "verbMemoSeen": carried, "propMemoHits": carried, "firstPropMemoHit": carried,
		"newReads": fresh, "conflicts": fresh, "heldVersions": fresh, "conflictLabel": carried, "readClocks": fresh,
		"valueSizes":  carried,
		"quotaSizes":  fresh,
		"waifClasses": fresh,
		"replayReads": fresh, // A renewed attempt is ineligible for single-snapshot replay.
	})
}

// #0.m[#0.handle]: the map is fetched, then the index expression reads a stale
// hot property and renews. The entry later taken from the fetched map was read
// at the old snapshot; a commit that changed it before the renewal must lose
// the task's commit (or keep the renewal from happening), never let the old
// entry commit beside the new counter (#1859).
func TestRenewalStartsWithFreshPropertyDescendantScratch(t *testing.T) {
	s, _, parent := hotReadFixture(t)
	child, ec := s.DirectTxn().CreateObject([]types.ObjID{parent}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	checkWalk := func(tx *StoreTxn) {
		t.Helper()
		var visited []types.ObjID
		tx.walkPropertyDescendants(parent, false, func(id types.ObjID, _ *Object) bool {
			visited = append(visited, id)
			return false
		})
		if len(visited) != 1 || visited[0] != child {
			t.Fatalf("descendants = %v, want [%d]", visited, child)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	checkWalk(tx)
	checkWalk(tx) // A repeated walk must reset the visited set.
	if tx.walk == nil || len(tx.walk.descendants.stack) == 0 || tx.walk.descendants.inUse {
		t.Fatal("completed walk did not leave reusable descendant scratch")
	}
	next := tx.renewAtCurrentClock(nil)
	if next == nil {
		t.Fatal("renewal of unchanged relationship reads was refused")
	}
	defer next.Release()
	if next.walk != nil {
		t.Fatal("renewal carried disposable walk scratch")
	}
	checkWalk(next)
}

func TestRenewalRebuildsAncestorList(t *testing.T) {
	s := testChainStore(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	before, ec := tx.AncestorsList(2, true, types.NewObj(2))
	if ec != types.E_NONE || tx.lastAncestors == nil {
		t.Fatal("missing original ancestor list")
	}
	next := tx.renewAtCurrentClock(nil)
	if next == nil {
		t.Fatal("unchanged renewal declined")
	}
	defer next.Release()
	if _, ok := next.parentsReads.get(2); !ok || next.lastAncestors != nil {
		t.Fatal("renewal must carry parent reads and discard the old result")
	}
	after, ec := next.AncestorsList(2, true, types.NewObj(2))
	if ec != types.E_NONE || !before.Identical(after) || next.lastAncestors == nil {
		t.Fatal("renewed lookup did not rebuild the ancestor list")
	}
}

func TestRenewalRebuildsScalarObservations(t *testing.T) {
	s := testChainStore(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if !tx.Valid(2) {
		t.Fatal("missing fixture")
	}
	flags, ec := tx.ObjectFlags(2)
	if ec != types.E_NONE || !tx.sawValid(2) || tx.lastFlags == nil {
		t.Fatal("cold scalar observations")
	}
	next := tx.renewAtCurrentClock(nil)
	if next == nil {
		t.Fatal("unchanged renewal declined")
	}
	defer next.Release()
	if next.seenValid != (seenObjects{}) || next.lastFlags != nil {
		t.Fatal("renewal retained image pointers")
	}
	if got, ec := next.ObjectFlags(2); ec != types.E_NONE || got != flags || !next.Valid(2) {
		t.Fatal("renewed observations changed")
	}
}

func TestRenewalInsideAKeyedReadKeepsTheEntryDependency(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pairs [][2]types.Value
	}{
		{name: "entry changed", pairs: [][2]types.Value{kv("a", 1), kv("b", 1)}},
		{name: "entry added", pairs: [][2]types.Value{kv("a", 1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := hotMapStore(t, tc.pairs...)
			tx := s.BeginSnapshot(0)
			captured, keyed, ec := tx.MapPropertyForKey(0, "m", false)
			if ec != types.E_NONE || !keyed {
				t.Fatalf("keyed fetch = %v, keyed %v", ec, keyed)
			}
			commitKeyed(t, s, "b", 99)
			next := renewAtHotRead(t, s, tx)
			defer next.Release()
			key := types.NewStr("b")
			v, present := captured.Value.MapGet(key)
			next.ObserveMapKey(0, "m", captured.Value, key)
			if !present {
				v = types.NewInt(-1)
			}
			if ec := next.SetPropertyValue(0, "handle", v); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := next.Commit(); ec == types.E_NONE {
				t.Fatalf("committed m[\"b\"] = %v from the old snapshot beside the renewed counter", v)
			}
		})
	}
}

// A keyed fetch in flight does not keep a renewal from happening when the map
// it fetched is still the current one; the entry read afterwards is still a
// dependency.
func TestRenewalInsideAKeyedReadOfAnUnchangedMap(t *testing.T) {
	s := hotMapStore(t, kv("a", 1), kv("b", 1))
	tx := s.BeginSnapshot(0)
	captured, _, _ := tx.MapPropertyForKey(0, "m", false)
	next := renewAtHotRead(t, s, tx)
	defer next.Release()
	if next == tx {
		t.Fatalf("not renewed although the fetched map is unchanged")
	}
	next.ObserveMapKey(0, "m", captured.Value, types.NewStr("b"))
	if ec := next.SetPropertyValue(0, "handle", types.NewInt(7)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	commitKeyed(t, s, "b", 3)
	mustLose(t, next, ConflictMapKey)
}

// After renewal the renewed transaction sees the map as it is at the new clock
// with its own keyed writes on it: an entry another commit changed before the
// renewal reads as that commit left it, and the commit keeps both (#1859).
func TestRenewalRebasesKeyedWritesOntoTheCurrentMap(t *testing.T) {
	s := hotMapStore(t, kv("a", 1), kv("b", 1))
	tx := s.BeginSnapshot(0)
	keyedWrite(t, tx, "a", 2)
	commitKeyed(t, s, "b", 99)
	next := renewAtHotRead(t, s, tx)
	defer next.Release()
	if next == tx {
		t.Fatalf("a transaction with a keyed write was not renewed")
	}
	if b, _ := keyedRead(t, next, "b"); b.Int() != 99 {
		t.Fatalf("m[\"b\"] after renewal = %v, want 99", b)
	}
	if a, _ := keyedRead(t, next, "a"); a.Int() != 2 {
		t.Fatalf("m[\"a\"] after renewal = %v, want the own write 2", a)
	}
	mustCommit(t, next)
	for key, want := range map[string]int64{"a": 2, "b": 99} {
		if got, _ := liveEntry(t, s, key); got != want {
			t.Fatalf("live m[%q] = %d, want %d", key, got, want)
		}
	}
}
