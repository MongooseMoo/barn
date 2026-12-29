package types

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/MongooseMoo/barn/internal/publication"
)

// WaifIdentitySize is the length of a WaifIdentity in bytes.
const WaifIdentitySize = 16

var waifIdentitySource = struct {
	sync.Mutex
	reader *bufio.Reader
}{reader: bufio.NewReaderSize(rand.Reader, 4096)}

// waifRep is the heap payload behind a TYPE_WAIF Value. WAIFs are prototype-based
// lightweight objects with mutable properties and REFERENCE semantics, matching
// ToastStunt: in Toast a TYPE_WAIF Var holds a `Waif *` pointer (structures.h:174);
// copying/aliasing a waif var only addref's that pointer (utils.cc:282-284) and
// var_dup explicitly refuses to duplicate the underlying waif (utils.cc:340-341 ->
// waif.cc:612 panics "can't dup waif yet"). Setting a property mutates the one
// shared waif in place (waif.cc:742 waif_put_prop), so the write is visible to
// every holder. A waif Value's ref points at a single waifRep; copying the Value
// copies only the ref, so all copies reference the SAME waif. This is NOT
// copy-on-write.
type waifRep struct {
	identity WaifIdentity
	class    ObjID // the waif's class object
	owner    ObjID // the waif's owner (the programmer who created it)
	// mu guards properties: concurrently running tasks can reach one waif
	// through a shared property value.
	mu         sync.RWMutex
	properties map[string]Value // property values
	layout     *WaifLayout      // restored class definitions until first attachment
	domain     *WaifDomain
	pending    *publication.Record // visibility of the last image, while being installed
	images     []*WaifImage        // oldest to newest; each published image is immutable
	recycled   atomic.Bool         // finalizer has started, including a suspended callback
	freed      atomic.Bool         // unreachable after its finalizer; its references are released
	tag        FinalizerTag        // creating task and escape state (finalizer_tag.go)
}

// BeginWaifRecycle claims the one finalizer invocation for this identity.
// Its suspended frame can release this same value back into the GC queue.
func (v Value) BeginWaifRecycle() bool {
	return v.waifRep().recycled.CompareAndSwap(false, true)
}

// WaifRecycleBegun reports whether BeginWaifRecycle has claimed this identity.
func (v Value) WaifRecycleBegun() bool { return v.waifRep().recycled.Load() }

// BeginWaifFree claims the one release of what a recycled identity's
// properties refer to. Call it once nothing can reach the WAIF any more.
func (v Value) BeginWaifFree() bool {
	return v.waifRep().freed.CompareAndSwap(false, true)
}

// WaifReferences returns the current property values of a WAIF that may hold
// another WAIF or an anonymous object.
func (v Value) WaifReferences() []Value {
	var held []Value
	v.visitWaifValues(false, func(value Value) {
		if value.MayHoldFinalizable() {
			held = append(held, value)
		}
	})
	return held
}

// NewWaif creates a waif value with the given class and owner. Each call allocates
// a distinct underlying waifRep, so two NewWaif results are independent references.
func NewWaif(class ObjID, owner ObjID) Value {
	var identity WaifIdentity
	waifIdentitySource.Lock()
	reader := waifIdentitySource.reader
	random, err := reader.Peek(WaifIdentitySize)
	if err == nil {
		copy(identity.swiss[:], random)
		_, err = reader.Discard(WaifIdentitySize)
	}
	waifIdentitySource.Unlock()
	if err != nil {
		panic(fmt.Sprintf("mint WAIF identity: %v", err))
	}
	return newWaifWithIdentity(class, owner, identity)
}

// NewWaifWithIdentity restores a waif with an identity previously returned by
// ParseWaifIdentity. It is intended for persistence readers; ordinary callers
// should use NewWaif so that a fresh, unguessable identity is minted.
func NewWaifWithIdentity(class ObjID, owner ObjID, identity WaifIdentity) Value {
	return newWaifWithIdentity(class, owner, identity)
}

func newWaifWithIdentity(class ObjID, owner ObjID, identity WaifIdentity) Value {
	return Value{tag: int32(TYPE_WAIF), finalization: valueContainsFinalizers, ref: unsafe.Pointer(&waifRep{
		identity: identity,
		class:    class,
		owner:    owner,
	})}
}

func (w *waifRep) literal() string {
	return fmt.Sprintf("<waif #%d>", w.class)
}

// equal implements waif identity equality. This remains MOO-visible reference
// equality like ToastStunt, but the swiss number lets that reference identity
// survive when the backing waifRep is reconstructed after a process boundary.
func (w *waifRep) equal(other *waifRep) bool {
	return w.identity == other.identity
}

// ---- Value-level waif API ----------------------------------------------

// Class returns the waif's class object id.
func (v Value) Class() ObjID { return v.waifRep().class }

// Owner returns the waif's owner object id.
func (v Value) Owner() ObjID { return v.waifRep().owner }

// GetProperty returns a property value by name.
func (v Value) GetProperty(name string) (Value, bool) {
	w := v.waifRep()
	w.mu.RLock()
	defer w.mu.RUnlock()
	val, ok := w.currentProperties()[name]
	return val, ok
}

// SetProperty initializes a detached WAIF during construction or deserialization.
// Once a store owns the value, writes must use its transaction publication API.
func (v Value) SetProperty(name string, value Value) Value {
	w := v.waifRep()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.domain != nil {
		panic("SetProperty on store-owned WAIF: use StoreTxn.SetWaifProperty")
	}
	w.setLocked(name, value)
	return v
}

// SetLoadedWaifLayout records the class definitions a restored WAIF's
// properties were saved under.
func (v Value) SetLoadedWaifLayout(layout *WaifLayout) {
	w := v.waifRep()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.domain != nil {
		panic("SetLoadedWaifLayout on store-owned WAIF")
	}
	w.layout = layout
}

// SetLoadedWaifImage replaces everything a restored WAIF was loaded with but
// its identity and owner.
func (v Value) SetLoadedWaifImage(class ObjID, properties map[string]Value, layout *WaifLayout) {
	w := v.waifRep()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.domain != nil {
		panic("SetLoadedWaifImage on store-owned WAIF")
	}
	w.class, w.layout, w.properties = class, layout, nil
	for name, value := range properties {
		w.setLocked(name, value)
	}
}

func (w *waifRep) setLocked(name string, value Value) {
	if w.properties == nil {
		w.properties = make(map[string]Value)
	}
	// Only a write that adds or removes a reference to a WAIF or anonymous
	// object can change waif-to-waif reachability; scalar and string writes
	// (the overwhelming majority) leave the memoized closure valid.
	if old, ok := w.properties[name]; (ok && old.MayHoldFinalizable()) || value.MayHoldFinalizable() {
		waifGraphEpoch.Add(1)
	}
	w.properties[name] = value
}

// waifGraphEpoch tracks changes to the reference graph, including publication
// and retirement of historical images used by semantic garbage collection.
var waifGraphEpoch atomic.Uint64

// WaifGraphEpoch changes whenever published or retained WAIF references may
// change. Equal values mean the semantic reachability graph is unchanged.
func WaifGraphEpoch() uint64 { return waifGraphEpoch.Load() }

// WaifIdentity is an opaque, comparable, process-independent identity token for
// a waif. Its 128-bit swiss number is unguessable and can be persisted without
// retaining or exposing the waif's Go allocation.
type WaifIdentity struct {
	swiss [WaifIdentitySize]byte
}

// String returns the canonical hexadecimal serialization of an identity.
func (identity WaifIdentity) String() string { return hex.EncodeToString(identity.swiss[:]) }

// AppendBytes appends the bytes of identity to dst.
func (identity WaifIdentity) AppendBytes(dst []byte) []byte { return append(dst, identity.swiss[:]...) }

// WaifIdentityFromBytes returns the identity AppendBytes wrote.
func WaifIdentityFromBytes(swiss [WaifIdentitySize]byte) WaifIdentity {
	return WaifIdentity{swiss: swiss}
}

// ParseWaifIdentity parses the canonical hexadecimal serialization of a WAIF
// identity.
func ParseWaifIdentity(encoded string) (WaifIdentity, error) {
	var identity WaifIdentity
	decoded, err := hex.DecodeString(encoded)
	if err != nil || len(decoded) != len(identity.swiss) {
		return WaifIdentity{}, fmt.Errorf("invalid WAIF identity %q", encoded)
	}
	copy(identity.swiss[:], decoded)
	return identity, nil
}

// WaifIdentity returns the stable identity token for this waif. Copies of one
// waif return equal tokens; independently created waifs return distinct tokens.
// It is only meaningful when Type()==TYPE_WAIF.
func (v Value) WaifIdentity() WaifIdentity { return v.waifRep().identity }

// AddWaifCleanup arranges for cleanup to run after this waif becomes
// unreachable. The callback must not retain v (directly or indirectly).
//
// This is intentionally the only lifecycle hook exposed for waifRep: callers
// can observe liveness without keeping the backing allocation alive.
func (v Value) AddWaifCleanup(cleanup func()) {
	AddWaifCleanup(v, func(run func()) { run() }, cleanup)
}

// AddWaifCleanup runs cleanup with arg after v becomes unreachable. Neither
// cleanup nor arg may retain v, directly or indirectly.
func AddWaifCleanup[T any](v Value, cleanup func(T), arg T) {
	runtime.AddCleanup(v.waifRep(), cleanup, arg)
}

// PropertyNames returns the names of all properties set on this waif.
func (v Value) PropertyNames() []string {
	w := v.waifRep()
	w.mu.RLock()
	defer w.mu.RUnlock()
	properties := w.currentProperties()
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	return names
}
