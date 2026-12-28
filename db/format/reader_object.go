package format

import (
	"bufio"
	"fmt"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
	"math"
	"strconv"
	"strings"
)

// asObjID reports whether v is an object reference (regular or anonymous) and,
// if so, returns its id. It mirrors the old `v.(types.ObjValue)` type assertion,
// which succeeded for both TYPE_OBJ and TYPE_ANON (anonymous objects were an
// ObjValue with anonymous=true).
func asObjID(v types.Value) (types.ObjID, bool) {
	if v.Type() == types.TYPE_OBJ || v.Type() == types.TYPE_ANON {
		return v.Obj(), true
	}
	return 0, false
}

// labelID tells readObjectCommon to identify the object by its "#N" label.
// Toast's ng_read_object (db_file.cc) uses the label only for anonymous
// objects (dbpriv_find_object(oid)); numbered objects take the next slot.
const labelID types.ObjID = -1

// readObject reads a single object identified by its label (anonymous objects).
func (database *Database) readObject(r *bufio.Reader) (*store.ObjectBuilder, error) {
	return database.readObjectCommon(r, true, labelID)
}

// readObjectCommon reads one object record. A numbered object is placed at
// slot, its record position, and its label is ignored, matching Toast's
// ng_read_object -> dbpriv_new_object(-1) and dbpriv_new_recycled_object.
// Pass labelID to use the label instead.
func (database *Database) readObjectCommon(r *bufio.Reader, hasLastMove bool, slot types.ObjID) (*store.ObjectBuilder, error) {
	// Read object ID line: "#123" or "#123 recycled"
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSpace(line)

	// Parse object ID
	var objID types.ObjID
	var recycled bool
	if strings.HasSuffix(line, " recycled") {
		// Recycled object
		line = strings.TrimSuffix(line, " recycled")
		recycled = true
	}
	if !strings.HasPrefix(line, "#") {
		return nil, fmt.Errorf("invalid object ID line: %s", line)
	}
	// Remove # and any spaces after it
	idStr := strings.TrimSpace(line[1:])
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse object ID: %w", err)
	}
	objID = types.ObjID(id)
	if slot != labelID {
		objID = slot
	}

	if recycled {
		// Recycled object - track for reuse but don't create full object
		database.RecycledObjs = append(database.RecycledObjs, objID)
		return nil, nil
	}

	obj := store.NewObjectBuilder(objID)

	// Read name
	name, err := readDBString(r)
	if err != nil {
		return nil, err
	}
	obj.SetName(name)

	// Read flags
	flags, err := readInt(r)
	if err != nil {
		return nil, err
	}
	obj.SetFlags(store.ObjectFlags(flags))

	// Read owner
	owner, err := readObjID(r)
	if err != nil {
		return nil, err
	}
	obj.SetOwner(owner)

	// Read location
	locVal, err := database.readValue(r)
	if err != nil {
		return nil, err
	}
	if id, ok := asObjID(locVal); ok {
		obj.SetLocation(id)
	} else {
		database.recordStartupRepair(fmt.Sprintf("#%d.location is not an object", objID))
		obj.SetLocation(types.ObjNothing)
	}

	if hasLastMove {
		lastMove, err := database.readValue(r)
		if err != nil {
			return nil, err
		}
		obj.SetLastMove(lastMove)
	}

	// Read contents
	contentsVal, err := database.readValue(r)
	if err != nil {
		return nil, err
	}
	if contentsVal.Type() == types.TYPE_LIST {
		validContents := true
		for i := 1; i <= contentsVal.Len(); i++ {
			if id, ok := asObjID(contentsVal.Get(i)); ok {
				obj.AppendContent(id)
			} else {
				validContents = false
			}
		}
		if !validContents {
			database.recordStartupRepair(fmt.Sprintf("#%d.contents is not a list of objects", objID))
			obj.SetContents(nil)
		}
	} else {
		database.recordStartupRepair(fmt.Sprintf("#%d.contents is not a list of objects", objID))
	}

	// Read parents
	parentsVal, err := database.readValue(r)
	if err != nil {
		return nil, err
	}
	// Parents can be either a single object or a list of objects
	if parentsVal.Type() == types.TYPE_LIST {
		validParents := true
		// Multiple parents (list)
		for i := 1; i <= parentsVal.Len(); i++ {
			if id, ok := asObjID(parentsVal.Get(i)); ok {
				obj.AppendParent(id)
			} else {
				validParents = false
			}
		}
		if !validParents {
			database.recordStartupRepair(fmt.Sprintf("#%d.parents is not an object or list of objects", objID))
			obj.SetParents(nil)
		}
	} else if id, ok := asObjID(parentsVal); ok {
		// Single parent (common case)
		if id != -1 {
			obj.AppendParent(id)
		}
	} else {
		database.recordStartupRepair(fmt.Sprintf("#%d.parents is not an object or list of objects", objID))
	}

	// Read children
	childrenVal, err := database.readValue(r)
	if err != nil {
		return nil, err
	}
	if childrenVal.Type() == types.TYPE_LIST {
		validChildren := true
		for i := 1; i <= childrenVal.Len(); i++ {
			if id, ok := asObjID(childrenVal.Get(i)); ok {
				obj.AppendChild(id)
			} else {
				validChildren = false
			}
		}
		if !validChildren {
			database.recordStartupRepair(fmt.Sprintf("#%d.children is not a list of objects", objID))
			obj.SetChildren(nil)
		}
	} else {
		database.recordStartupRepair(fmt.Sprintf("#%d.children is not a list of objects", objID))
	}

	// Read verb count
	verbCount, err := readInt(r)
	if err != nil {
		return nil, err
	}
	if verbCount < 0 {
		return nil, fmt.Errorf("invalid object verb count %d", verbCount)
	}

	// Read verb metadata
	for i := 0; i < verbCount; i++ {
		verb, err := readVerbMetadata(r)
		if err != nil {
			return nil, err
		}
		obj.AppendVerb(verb)
	}

	propDefs, err := database.readPropDefs(r, objID)
	if err != nil {
		return nil, err
	}
	propDefCount := len(propDefs)

	// Read total property count (including inherited)
	totalPropCount, err := readInt(r)
	if err != nil {
		return nil, err
	}
	if totalPropCount < 0 {
		return nil, fmt.Errorf("invalid property value count %d", totalPropCount)
	}

	// Store PropDefsCount for later name resolution
	obj.SetPropDefsCount(propDefCount)
	slots := &database.loadedSlots
	slots.Reset(min(totalPropCount, maxTrustedSlotCount))

	// Read property values. They are kept by position: an inherited slot's
	// name is known only once every object's definitions have been read.
	for i := 0; i < totalPropCount; i++ {
		// The first propDefCount entries are the property definitions added on
		// this object (vs. inherited slots). Mark them Defined so properties()
		// reports them, matching Toast.
		defined := i < propDefCount

		// Value
		propValue, err := database.readValue(r)
		if err != nil {
			propName := inheritedSlotPlaceholder(i)
			if defined {
				propName = propDefs[i]
			}
			return nil, fmt.Errorf("prop %d (%s) value: %w", i, propName, err)
		}

		// If value is nil, this is a CLEAR property (type code 5)
		// It should inherit its value from the parent object
		clear := propValue.IsNone()

		// Owner
		propOwner, err := readObjID(r)
		if err != nil {
			return nil, err
		}

		// Perms
		perms, err := readInt(r)
		if err != nil {
			return nil, err
		}

		slots.Append(store.NewProperty(propValue, propOwner, store.PropertyPerms(perms), clear, defined))
	}
	obj.SetPropOrder(propDefs[:min(propDefCount, totalPropCount)])
	obj.SetLoadedSlots(slots)

	return obj, nil
}

// maxTrustedSlotCount is the most property slots a reader allocates up front
// on the file's word for an object's slot count.
const maxTrustedSlotCount = 1 << 16

// inheritedSlotPlaceholder names positional slot i until, or in place of, the
// name its ancestry gives it.
func inheritedSlotPlaceholder(i int) string {
	return fmt.Sprintf("_inherited_%d", i)
}

// readAnonymousObjects reads the anonymous-objects section (v17), which Toast
// emits as batches of genuinely-anonymous objects terminated by a 0 count.
//
// Anonymous objects do NOT live in the regular numbered object space: in Toast
// they are created lazily from _TYPE_ANON references (in tasks, values, or
// pending finalizations) and the anon section merely fills in objects that were
// already allocated. Their numeric ids may collide with recycled regular slots,
// so they MUST be tracked out-of-band rather than keyed into Database.Objects by
// numeric id. Keying them into Objects (as a prior implementation did) both
// produced phantom regular objects pointing at recycled ids (spurious parent
// drops) and caused the writer to re-emit numbered objects into the anon
// section, which crashes Toast's loader.
func (database *Database) readAnonymousObjects(r *bufio.Reader) error {
	for {
		count, err := readInt(r)
		if err != nil {
			return err
		}
		if count == 0 {
			// End of anonymous objects
			break
		}
		if count < 0 {
			return fmt.Errorf("invalid anonymous object count %d", count)
		}
		for i := 0; i < count; i++ {
			obj, err := database.readObject(r)
			if err != nil {
				return err
			}
			if obj != nil {
				// The verb code section names the object by the id it was
				// saved under; everything else by its identity, as the
				// _TYPE_ANON values read for it do (readValue).
				saved := obj.ID()
				// A negative id names no object, and an id past
				// MaxInt64-AnonymousIdentityBase has no identity, so
				// neither can be an anonymous object. Toast finds the
				// object by this id among those its references created
				// (ng_read_object -> dbpriv_find_object) and has none.
				if saved < 0 || saved > math.MaxInt64-store.AnonymousIdentityBase {
					return fmt.Errorf("anonymous object %d of %d has invalid id #%d", i+1, count, saved)
				}
				// Toast fills one object per saved id (ng_read_object),
				// so a second record under the same id would overwrite
				// it and list it twice among its parents' anonymous
				// children. The store holds one object per identity.
				if database.loadedAnonymous[saved] != nil {
					return fmt.Errorf("anonymous object %d of %d duplicates id #%d", i+1, count, saved)
				}
				obj.SetLoadedAnonymousIdentity()
				database.AnonymousObjs = append(database.AnonymousObjs, obj)
				if database.loadedAnonymous == nil {
					database.loadedAnonymous = make(map[types.ObjID]*store.ObjectBuilder)
				}
				database.loadedAnonymous[saved] = obj
			}
		}
	}
	return nil
}

// readVerbCode reads verb code section
func (database *Database) readVerbCode(r *bufio.Reader) error {
	// Read verb reference: #objnum:verbindex
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	line = strings.TrimSpace(line)

	// Parse #123:0 format
	parts := strings.Split(line, ":")
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "#") {
		return fmt.Errorf("invalid verb reference: %s", line)
	}

	objID, err := strconv.ParseInt(parts[0][1:], 10, 64)
	if err != nil {
		return fmt.Errorf("parse verb object ID: %w", err)
	}

	verbIndex, err := strconv.Atoi(parts[1])
	if err != nil {
		return fmt.Errorf("parse verb index: %w", err)
	}

	// Read code lines until "."
	var codeLines []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimRight(line, "\n\r")
		if line == "." {
			break
		}
		codeLines = append(codeLines, line)
	}

	// Store code in verb using the builder's ordered verb list for proper indexing
	obj := database.Objects[types.ObjID(objID)]
	if obj == nil {
		// Recycled numbered slots have no builder, so an anonymous object
		// using such a saved ID also resolves through this separate index.
		obj = database.loadedAnonymous[types.ObjID(objID)]
	}
	if obj != nil {
		obj.SetVerbCodeByIndex(verbIndex, codeLines)
	}

	return nil
}

// readPropDefs reads an object's property definition count and names. Toast
// logs a definition named like a built-in property, in any case, and keeps it
// (src/db_file.cc, where propdefs are read).
func (database *Database) readPropDefs(r *bufio.Reader, objID types.ObjID) ([]string, error) {
	propDefCount, err := readInt(r)
	if err != nil {
		return nil, err
	}
	if propDefCount < 0 {
		return nil, fmt.Errorf("invalid property definition count %d", propDefCount)
	}
	propDefs := make([]string, 0, min(propDefCount, maxTrustedCount))
	for i := 0; i < propDefCount; i++ {
		name, err := readDBString(r)
		if err != nil {
			return nil, err
		}
		if bytecode.IsBuiltinPropertyName(name) {
			database.recordStartupRepair(fmt.Sprintf("DB_WARNING: Property #%d.%s has a reserved name", objID, name))
		}
		propDefs = append(propDefs, name)
	}
	return propDefs, nil
}

// readVerbMetadata reads what writeVerbMetadata wrote.
func readVerbMetadata(r *bufio.Reader) (store.Verb, error) {
	name, err := readDBString(r)
	if err != nil {
		return store.Verb{}, err
	}
	owner, err := readObjID(r)
	if err != nil {
		return store.Verb{}, err
	}
	// Perms hold the direct and indirect object specs in their higher bits.
	perms, err := readInt(r)
	if err != nil {
		return store.Verb{}, err
	}
	prep, err := readInt(r)
	if err != nil {
		return store.Verb{}, err
	}
	argSpec := store.VerbArgs{
		This: argSpecFromCode((perms >> 4) & 0x3),
		Prep: prepFromCode(prep),
		That: argSpecFromCode((perms >> 6) & 0x3),
	}
	return store.NewVerbWithNamesString(name, owner, store.VerbPerms(perms&0xF), argSpec, nil), nil
}
