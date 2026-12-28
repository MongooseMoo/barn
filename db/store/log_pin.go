package store

import (
	"context"
	"strings"

	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/types"
)

// LogPin keeps every WAIF as it was at one moment readable until Release.
type LogPin struct{ tx *StoreTxn }

// PinForLog pins the store at a moment when no task holds the exclusive commit
// gate, so none has published only part of what it does under it. Changes up to
// that moment may still be on their way to the recorder.
func (s *Store) PinForLog(ctx context.Context) (*LogPin, error) {
	grant, err := s.commitGate.Acquire(ctx, commitgate.Shared)
	if err != nil {
		return nil, err
	}
	defer grant.Release()
	tx := &StoreTxn{store: s}
	tx.readTS = tx.pinCurrent(ptrShard(tx))
	return &LogPin{tx: tx}, nil
}

// Clock returns the pinned moment.
func (p *LogPin) Clock() uint64 { return p.tx.readTS }

// Release lets the store forget the moment.
func (p *LogPin) Release() { p.tx.Release() }

// Waif returns the image v had at the pinned moment.
func (p *LogPin) Waif(v types.Value) (*types.WaifImage, bool) {
	return v.WaifImageAt(p.tx.store.waifs.domain, p.tx.readTS)
}

// DefinitionPlace says where a property name is defined.
type DefinitionPlace struct {
	Name   string
	Object types.ObjID
	Index  int
}

// WaifDefinitions lists every WAIF property the objects define at the pinned
// moment.
func (p *LogPin) WaifDefinitions() []DefinitionPlace {
	var places []DefinitionPlace
	for id := types.ObjID(0); id <= p.tx.store.highWater(); id++ {
		obj := p.tx.object(id)
		if obj == nil {
			continue
		}
		for i, name := range obj.propOrder {
			if strings.HasPrefix(name, ":") {
				places = append(places, DefinitionPlace{Name: name, Object: id, Index: i})
			}
		}
	}
	return places
}

// IsRecycled reports whether the image is of a recycled object.
func (o *Object) IsRecycled() bool { return o.recycled }
