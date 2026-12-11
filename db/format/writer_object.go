package format

import (
	"strconv"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// writePlayers writes the players section
func (w *Writer) writePlayers() error {
	players := w.snapshot.Players
	if err := w.writeInt(len(players)); err != nil {
		return err
	}
	for _, playerID := range players {
		if err := w.writeObjID(playerID); err != nil {
			return err
		}
	}
	return nil
}

// writeObjects writes all regular (non-anonymous) objects
func (w *Writer) writeObjects() error {
	// Get max object ID for regular objects
	maxID := w.snapshot.MaxObject

	// Write count (includes recycled slots, #0 through maxID)
	if err := w.writeInt(int(maxID) + 1); err != nil {
		return err
	}

	// Write objects in order, including recycled placeholders
	for id := types.ObjID(0); id <= maxID; id++ {
		obj := w.snapshot.Objects[id]
		if obj == nil || obj.Recycled {
			// Recycled object - just write marker
			if err := w.writeIntLine("# ", int64(id), " recycled"); err != nil {
				return err
			}
		} else if !obj.Anonymous {
			// Regular object
			if err := w.writeObject(obj); err != nil {
				return err
			}
		} else {
			// Anonymous objects in regular slots shouldn't happen, but handle as recycled
			if err := w.writeIntLine("# ", int64(id), " recycled"); err != nil {
				return err
			}
		}
	}

	return nil
}

// writeAnonymousObjects writes the anonymous-objects section.
//
// The snapshot only places reference-reachable anonymous objects in
// AnonymousObjects (see Store.Snapshot). Regular/numbered objects must NEVER
// appear here: Toast re-creates anon objects lazily from _TYPE_ANON references
// and the section merely fills in objects it already allocated, so an
// unreachable (never-referenced) anon record makes Toast dereference a
// never-created slot and crash. For a world with no live anonymous references
// this section is therefore just the single 0 terminator, matching canonical
// Toast output.
func (w *Writer) writeAnonymousObjects() error {
	anons := w.snapshot.AnonymousObjects

	// Write anonymous objects in batches (ToastStunt allows multiple batches);
	// we write all reachable anon objects in one batch.
	if len(anons) > 0 {
		if err := w.writeInt(len(anons)); err != nil {
			return err
		}
		for _, obj := range anons {
			if err := w.writeObject(obj); err != nil {
				return err
			}
		}
	}

	// Terminator - always write 0 to end anonymous objects section
	return w.writeInt(0)
}

// writeObject writes a single object
func (w *Writer) writeObject(obj *store.SnapshotObject) error {
	// Object ID line
	if err := w.writeIntLine("#", int64(obj.ID), ""); err != nil {
		return err
	}

	// Name
	if err := w.writeDBString(obj.Name); err != nil {
		return err
	}

	// Flags
	if err := w.writeInt(int(obj.Flags)); err != nil {
		return err
	}

	// Owner
	if err := w.writeObjID(obj.Owner); err != nil {
		return err
	}

	// Location as typed value
	if err := w.writeValue(types.NewObj(obj.Location)); err != nil {
		return err
	}

	// last_move
	if err := w.writeValue(obj.LastMove); err != nil {
		return err
	}

	// Contents as list of OBJ values
	if err := w.writeObjectList(obj.Contents); err != nil {
		return err
	}

	// Parents - single OBJ if one parent, list if multiple, #-1 if none
	if err := w.writeParents(obj.Parents); err != nil {
		return err
	}

	// Children as list of OBJ values
	if err := w.writeObjectList(obj.Children); err != nil {
		return err
	}

	// Verb metadata
	if err := w.writeInt(len(obj.VerbList)); err != nil {
		return err
	}
	for _, verb := range obj.VerbList {
		if err := w.writeVerbMetadata(verb); err != nil {
			return err
		}
	}

	// Properties
	if err := w.writeProperties(obj); err != nil {
		return err
	}

	return nil
}

// writeObjectList writes a list of object IDs as a MOO list value
func (w *Writer) writeObjectList(ids []types.ObjID) error {
	if err := w.writeInt(TypeList); err != nil {
		return err
	}
	if err := w.writeInt(len(ids)); err != nil {
		return err
	}
	for _, id := range ids {
		if err := w.writeValue(types.NewObj(id)); err != nil {
			return err
		}
	}
	return nil
}

// writeParents writes parents - single OBJ if one, list if multiple, #-1 if none
func (w *Writer) writeParents(parents []types.ObjID) error {
	switch len(parents) {
	case 0:
		return w.writeValue(types.NewObj(-1))
	case 1:
		return w.writeValue(types.NewObj(parents[0]))
	default:
		return w.writeObjectList(parents)
	}
}

// writeVerbMetadata writes verb metadata (not code)
func (w *Writer) writeVerbMetadata(verb store.VerbView) error {
	// Verb name (all names joined by space)
	if err := w.writeVerbNames(verb.Names); err != nil {
		return err
	}

	// Owner
	if err := w.writeObjID(verb.Owner); err != nil {
		return err
	}

	// Perms (encoded with argspec in higher bits)
	perms := int(verb.Perms)
	perms |= argSpecToCode(verb.ArgSpec.This) << 4
	perms |= argSpecToCode(verb.ArgSpec.That) << 6
	if err := w.writeInt(perms); err != nil {
		return err
	}

	// Prep
	return w.writeInt(prepToCode(verb.ArgSpec.Prep))
}

// writeProperties writes property definitions and values.
// Property order is recomputed from the parent chain at dump time to ensure
// round-trip correctness even when properties are added/modified at runtime.
func (w *Writer) writeProperties(obj *store.SnapshotObject) error {
	propNames := w.snapshot.OrderedPropertyNames(obj.ID)

	// Write propdef count (properties defined on this object)
	propDefsCount := obj.PropDefsCount
	if propDefsCount > propNames.Len() {
		propDefsCount = propNames.Len()
	}
	if err := w.writeInt(propDefsCount); err != nil {
		return err
	}

	// Write propdef names for properties defined on this object.
	// In self-first order, local propdefs are the leading PropDefsCount names.
	for i := 0; i < propDefsCount; i++ {
		if err := w.writeDBString(propNames.At(i)); err != nil {
			return err
		}
	}

	// Write total property count (including inherited)
	if err := w.writeInt(propNames.Len()); err != nil {
		return err
	}

	// Write all property values in parent-chain order. The name list carries
	// display case (from propOrder); the captured table uses canonical keys.
	for i := range propNames.Len() {
		name := propNames.At(i)
		prop, ok := obj.Property(name)
		if !ok {
			// Missing property - write as clear
			if err := w.writeInt(TypeClear); err != nil {
				return err
			}
			if err := w.writeObjID(-1); err != nil {
				return err
			}
			if err := w.writeInt(0); err != nil {
				return err
			}
			continue
		}

		if err := w.writeProperty(checkpointRowFault(name, prop)); err != nil {
			return err
		}
	}

	return nil
}

// writeProperty writes a single property value, owner, and perms
func (w *Writer) writeProperty(view store.PropertyView) error {
	// Value (or CLEAR type code if clear)
	if view.Clear {
		if err := w.writeInt(TypeClear); err != nil {
			return err
		}
	} else {
		if err := w.writeValue(view.Value); err != nil {
			return err
		}
	}

	// Owner
	if err := w.writeObjID(view.Owner); err != nil {
		return err
	}

	// Perms
	return w.writeInt(int(view.Perms))
}

// writeVerbCodeSections writes all verb code sections
func (w *Writer) writeVerbCodeSections() error {
	objects := [2][]*store.SnapshotObject{w.snapshot.AllObjects, w.snapshot.AnonymousObjects}
	count := 0
	for _, group := range objects {
		for _, obj := range group {
			if obj == nil || obj.Recycled {
				continue
			}
			for _, view := range obj.VerbList {
				// Empty-but-present programs still need an entry; verbs that
				// were never programmed do not.
				if view.HasProgram {
					count++
				}
			}
		}
	}

	// Write verb count
	if err := w.writeInt(count); err != nil {
		return err
	}

	// Traverse the snapshot again instead of retaining a reference per program.
	for _, group := range objects {
		for _, obj := range group {
			if obj == nil || obj.Recycled {
				continue
			}
			for idx, view := range obj.VerbList {
				if !view.HasProgram {
					continue
				}
				// Verb location: #objnum:verbindex
				if err := w.writeVerbLocation(obj.ID, idx); err != nil {
					return err
				}
				for _, line := range view.Code {
					if err := w.writeSourceLine(line); err != nil {
						return err
					}
				}
				if err := w.writeString("."); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// writeVerbNames writes a verb's names joined by single spaces as one line.
func (w *Writer) writeVerbNames(names []string) error {
	for i, name := range names {
		if i > 0 {
			if err := w.w.WriteByte(' '); err != nil {
				return err
			}
		}
		if _, err := w.w.WriteString(name); err != nil {
			return err
		}
	}
	return w.w.WriteByte('\n')
}

// writeVerbLocation writes a verb program's "#<object>:<index>" line.
func (w *Writer) writeVerbLocation(id types.ObjID, index int) error {
	buf := append(w.numBuf[:0], '#')
	buf = strconv.AppendInt(buf, int64(id), 10)
	buf = append(buf, ':')
	buf = strconv.AppendInt(buf, int64(index), 10)
	buf = append(buf, '\n')
	_, err := w.w.Write(buf)
	return err
}
