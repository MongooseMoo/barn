package store

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/MongooseMoo/barn/internal/replay"
	"github.com/MongooseMoo/barn/types"
)

// ReplayReads retains the first image, including its absence, observed by a
// traced transaction. Published images are immutable. Capturing the pointer
// before privatization also preserves the preimage of an ordinary staged write.
type ReplayReads struct {
	images       map[types.ObjID]*Object
	allowed      map[types.ObjID]struct{}
	firstMissing *types.ObjID
	anonymous    bool
}

// TraceReplayReads associates a collector with a fresh transaction. A nil
// allowlist selects recording. During replay, a nonnil allowlist distinguishes
// recorded absence from an object that the bundle never recorded.
func (tx *StoreTxn) TraceReplayReads(allowed map[types.ObjID]struct{}) *ReplayReads {
	reads := &ReplayReads{allowed: maps.Clone(allowed)}
	tx.ensureMeta().replayReads = reads
	// Aggregate memos can answer a resolution without visiting its ancestors.
	// The underlying transaction must observe their images in both modes.
	tx.verbMemoDisabled = true
	tx.propMemoDisabled = true
	return reads
}

func (r *ReplayReads) check(id types.ObjID) bool {
	if r.allowed == nil {
		return true
	}
	if _, ok := r.allowed[id]; ok {
		return true
	}
	if r.firstMissing == nil {
		r.firstMissing = &id
	}
	return false
}

func (r *ReplayReads) record(id types.ObjID, image *Object) {
	if r.allowed != nil {
		return
	}
	if image != nil && image.anonymous {
		r.anonymous = true
	}
	if _, seen := r.images[id]; !seen {
		lazySet(&r.images, id, image)
	}
}

func (r *ReplayReads) ReadAnonymous() bool { return r.anonymous }

func (r *ReplayReads) Err() error {
	if r.firstMissing != nil {
		return fmt.Errorf("unrecorded read of object #%d", *r.firstMissing)
	}
	return nil
}

// ReplayReadWaif reports whether the attempt opened any WAIF image.
func (tx *StoreTxn) ReplayReadWaif() bool {
	return len(tx.waifs) != 0
}

func (tx *StoreTxn) StopTracingReplayReads() {
	if tx.meta != nil {
		tx.meta.replayReads = nil
	}
}

// ReplayImage describes exactly one recorded object lookup. A nil Image is
// an observed absence. A recycled slot is distinct from an absent one.
type ReplayImage struct {
	ID      types.ObjID
	Image   *ReplayObject
	Missing bool
}

type ReplayObject struct {
	Name                        string
	Owner, Location             types.ObjID
	Flags                       ObjectFlags
	LastMove                    replay.Value
	Recycled                    bool
	Parents, Children, Contents []types.ObjID
	PropertyOrder               []string
	PropertyCount               int
	Properties                  []ReplayProperty
	Verbs                       []ReplayVerb
}

type ReplayProperty struct {
	Name           string
	Value          replay.Value
	Owner          types.ObjID
	Perms          PropertyPerms
	Clear, Defined bool
}

type ReplayVerb struct {
	Names, Code []string
	Owner       types.ObjID
	Perms       VerbPerms
	Args        VerbArgs
	HasProgram  bool
}

// Images materializes the successful observation only once eligibility has
// been established. A full image that needs an identity table cannot be
// serialized by this replay format.
func (r *ReplayReads) Images() ([]ReplayImage, error) {
	images := make([]ReplayImage, 0, len(r.images))
	for _, id := range slices.Sorted(maps.Keys(r.images)) {
		obj := r.images[id]
		entry := ReplayImage{ID: id, Missing: obj == nil}
		if obj != nil {
			if obj.anonymous || obj.lastMove.MayHoldFinalizable() {
				return nil, fmt.Errorf("identity-bearing object image")
			}
			image := &ReplayObject{
				Name: obj.name, Owner: obj.owner, Location: obj.location, Flags: obj.flags,
				LastMove: replay.Value{Value: obj.lastMove}, Recycled: obj.recycled,
				Parents: slices.Clone(obj.parents), Children: slices.Clone(obj.children), Contents: slices.Clone(obj.contents),
				PropertyOrder: slices.Clone(obj.propOrder), PropertyCount: obj.propDefsCount,
			}
			for key, property := range obj.properties.all() {
				if property.value.MayHoldFinalizable() {
					return nil, fmt.Errorf("identity-bearing property image")
				}
				image.Properties = append(image.Properties, ReplayProperty{
					Name: key, Value: replay.Value{Value: property.value}, Owner: property.owner,
					Perms: property.perms, Clear: property.clear, Defined: property.defined,
				})
			}
			slices.SortFunc(image.Properties, func(a, b ReplayProperty) int {
				return cmp.Compare(a.Name, b.Name)
			})
			for _, verb := range obj.verbList {
				if verb == nil {
					return nil, fmt.Errorf("missing verb in object image")
				}
				image.Verbs = append(image.Verbs, ReplayVerb{
					Names: slices.Clone(verb.names), Code: slices.Clone(verb.code),
					Owner: verb.owner, Perms: verb.perms, Args: verb.argSpec, HasProgram: verb.hasProgram,
				})
			}
			entry.Image = image
		}
		images = append(images, entry)
	}
	return images, nil
}

// StoreFromReplayImages constructs only the recorded numbered world.
func StoreFromReplayImages(images []ReplayImage) (*Store, map[types.ObjID]struct{}, error) {
	world := NewStore()
	allowed := make(map[types.ObjID]struct{}, len(images))
	for _, entry := range images {
		if _, duplicate := allowed[entry.ID]; duplicate {
			return nil, nil, fmt.Errorf("duplicate replay image for #%d", entry.ID)
		}
		allowed[entry.ID] = struct{}{}
		if (entry.Image == nil) != entry.Missing {
			return nil, nil, fmt.Errorf("invalid recorded absence for #%d", entry.ID)
		}
		if entry.Image == nil {
			continue
		}
		if entry.ID < 0 || entry.ID >= AnonymousIdentityBase {
			return nil, nil, fmt.Errorf("invalid numbered replay image #%d", entry.ID)
		}
		if err := addReplayImage(world, entry.ID, entry.Image); err != nil {
			return nil, nil, err
		}
	}
	return world, allowed, nil
}

func addReplayImage(world *Store, id types.ObjID, image *ReplayObject) error {
	if image.PropertyCount < 0 || image.PropertyCount > len(image.PropertyOrder) {
		return fmt.Errorf("invalid replay property definition count for #%d", id)
	}
	b := NewObjectBuilder(id)
	b.SetName(image.Name)
	b.SetOwner(image.Owner)
	b.SetLocation(image.Location)
	b.SetFlags(image.Flags)
	b.SetLastMove(image.LastMove.Value)
	b.SetParents(slices.Clone(image.Parents))
	b.SetChildren(slices.Clone(image.Children))
	b.SetContents(slices.Clone(image.Contents))
	b.SetPropOrder(slices.Clone(image.PropertyOrder))
	b.SetPropDefsCount(image.PropertyCount)
	for _, p := range image.Properties {
		if _, exists := b.Property(p.Name); exists {
			return fmt.Errorf("duplicate replay property for #%d", id)
		}
		b.SetProperty(p.Name, NewProperty(p.Value.Value, p.Owner, p.Perms, p.Clear, p.Defined))
	}
	for _, row := range image.Verbs {
		verb := NewVerb(slices.Clone(row.Names), row.Owner, row.Perms, row.Args, slices.Clone(row.Code))
		verb.hasProgram = row.HasProgram
		b.AppendVerb(verb)
	}
	b.obj.recycled = image.Recycled
	return world.Add(b.Build())
}
