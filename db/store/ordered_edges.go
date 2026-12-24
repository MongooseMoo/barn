package store

import (
	"math"
	"slices"
	"sync"

	"github.com/MongooseMoo/barn/types"
)

// Ordered inverse edges. Small collections are ordinary slices. Wide ones
// have immutable indexed blocks; a private edit copies the directory and
// only the affected block. Both the transaction and the commit rebase use
// the same representation and preserve MOO order.
type orderedEdges struct {
	flat []types.ObjID
	wide *edgeDirectory
}

// Object images are shallow-copied. Keep the once and its result together
// behind a pointer so every reader of the same contents shares one MOO list.
type objectContents struct {
	orderedEdges
	list *contentsList
}

type contentsList struct {
	once  sync.Once
	value types.Value
}

func newContents(edges orderedEdges) objectContents {
	c := objectContents{orderedEdges: edges}
	if edges.len() != 0 {
		c.list = new(contentsList)
	}
	return c
}

func (c *objectContents) value() types.Value {
	if c.list == nil {
		return types.NewEmptyList()
	}
	c.list.once.Do(func() { c.list.value = types.NewObjectList(c.ids()) })
	return c.list.value
}

func (c *objectContents) replace(oldID, newID types.ObjID) bool {
	if !c.orderedEdges.replace(oldID, newID) {
		return false
	}
	*c = newContents(c.orderedEdges)
	return true
}

const wideEdgeThreshold = 1024

type edgeDirectory struct {
	count, width int
	blocks       []*edgeBlock
}

type edgeBlock struct {
	ids     []types.ObjID
	members map[types.ObjID]struct{}
}

func newEdgeBlock(ids []types.ObjID) *edgeBlock {
	b := &edgeBlock{ids: slices.Clip(ids), members: make(map[types.ObjID]struct{}, len(ids))}
	for _, id := range ids {
		b.members[id] = struct{}{}
	}
	return b
}

// ids must be private or immutable.
func edgesFrom(ids []types.ObjID) orderedEdges {
	if len(ids) < wideEdgeThreshold {
		return orderedEdges{flat: ids}
	}
	width := int(math.Sqrt(float64(len(ids))))
	d := &edgeDirectory{count: len(ids), width: width, blocks: make([]*edgeBlock, 0, len(ids)/width+1)}
	for block := range slices.Chunk(ids, width) {
		d.blocks = append(d.blocks, newEdgeBlock(block))
	}
	return orderedEdges{wide: d}
}

func (e orderedEdges) len() int {
	if e.wide != nil {
		return e.wide.count
	}
	return len(e.flat)
}

func (e orderedEdges) ids() []types.ObjID {
	if e.wide == nil {
		return e.flat
	}
	out := make([]types.ObjID, 0, e.wide.count)
	for _, b := range e.wide.blocks {
		out = append(out, b.ids...)
	}
	return out
}

func (e orderedEdges) copyIDs() []types.ObjID {
	if e.wide != nil {
		return e.ids()
	}
	return slices.Clone(e.flat)
}

func (e orderedEdges) clone() orderedEdges {
	if e.wide != nil {
		return e
	}
	return edgesFrom(slices.Clone(e.flat))
}

func (e orderedEdges) contains(id types.ObjID) bool {
	if e.wide == nil {
		return slices.Contains(e.flat, id)
	}
	for _, b := range e.wide.blocks {
		if _, ok := b.members[id]; ok {
			return true
		}
	}
	return false
}

func (e orderedEdges) edit(d contentsDelta) orderedEdges {
	if e.wide == nil {
		if !d.add {
			return orderedEdges{flat: removeObjID(e.flat, d.id)}
		}
		// Private staging of a single append needs no growth capacity.
		if d.position == 0 || d.position > int64(len(e.flat)) {
			d.position = int64(len(e.flat) + 1)
		}
		return edgesFrom(insertObjIDAtMOOPosition(e.flat, d.id, d.position))
	}
	old := e.wide
	var next *edgeDirectory
	position := d.position
	if position == 0 || position > int64(old.count) {
		position = int64(old.count + 1)
	}
	for i, block := range old.blocks {
		if d.add {
			if position > int64(len(block.ids)) && i+1 < len(old.blocks) {
				position -= int64(len(block.ids))
				continue
			}
		} else if _, ok := block.members[d.id]; !ok {
			continue
		}
		if next == nil {
			next = &edgeDirectory{count: old.count, width: old.width, blocks: slices.Clone(old.blocks)}
		}
		var ids []types.ObjID
		if d.add {
			ids = insertObjIDAtMOOPosition(block.ids, d.id, position)
		} else {
			ids = removeObjID(block.ids, d.id)
		}
		next.count += len(ids) - len(block.ids)
		if len(ids) == 0 {
			next.blocks[i] = nil
		} else if len(ids) > 2*old.width {
			next.blocks[i] = newEdgeBlock(ids[:old.width])
			next.blocks = slices.Insert(next.blocks, i+1, newEdgeBlock(ids[old.width:]))
		} else {
			next.blocks[i] = newEdgeBlock(ids)
		}
		if d.add {
			break
		}
	}
	if next == nil {
		return e
	}
	next.blocks = slices.DeleteFunc(next.blocks, func(b *edgeBlock) bool { return b == nil })
	e.wide = next
	// Bound fragmentation and rebalance only after a substantial size
	// change. Hysteresis avoids rebuilding on every threshold crossing.
	if next.count < wideEdgeThreshold/2 || next.count < next.width*next.width/4 || len(next.blocks) > 4*next.width {
		return edgesFrom(e.ids())
	}
	return e
}

func (e orderedEdges) apply(deltas []contentsDelta) orderedEdges {
	// A long removal batch is cheaper in a single pass.
	if e.wide == nil || len(deltas) >= e.wide.width {
		return edgesFrom(applyContentsDeltas(e.ids(), deltas))
	}
	for _, delta := range deltas {
		if !delta.add || !e.contains(delta.id) {
			e = e.edit(delta)
		}
	}
	return e
}

func (e *orderedEdges) replace(oldID, newID types.ObjID) bool {
	if !e.contains(oldID) {
		return false
	}
	ids := e.copyIDs()
	replaceObjID(ids, oldID, newID)
	*e = edgesFrom(ids)
	return true
}
