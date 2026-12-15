package store

import "github.com/MongooseMoo/barn/types"

type directOption struct {
	root, options *Object
	value         types.Value
}

// TaskOption reads an option at the caller's view. Cache only direct scalar
// hits whose complete dependency set is two immutable numbered images.
// Inherited slots, anonymous objects and snapshots use normal resolution.
func (tx *StoreTxn) TaskOption(name string) types.Value {
	if tx.direct {
		var index int
		switch name {
		case "fg_ticks":
			index = 0
		case "fg_seconds":
			index = 1
		case "bg_ticks":
			index = 2
		case "bg_seconds":
			index = 3
		case "finished_tasks_limit":
			index = 4
		case "task_lag_threshold":
			index = 5
		case "max_stack_depth":
			index = 6
		default:
			index = -1
		}
		if index >= 0 {
			if value, ok := tx.store.directTaskOption(index, name); ok {
				return value
			}
		}
	}
	options, ec := tx.FindProperty(0, "server_options")
	if ec == types.E_NONE && options.Value.Type() == types.TYPE_OBJ {
		if prop, ec := tx.FindProperty(options.Value.Obj(), name); ec == types.E_NONE {
			return prop.Value
		}
	}
	return types.Unbound
}

func (s *Store) directTaskOption(index int, name string) (types.Value, bool) {
	defer s.mu.lockReader().RUnlock()
	root := s.load(0)
	slot := &s.taskOptions[index]
	if cached := slot.Load(); cached != nil && root == cached.root && s.load(cached.options.id) == cached.options {
		return cached.value, true
	}
	if validLiveObject(root) {
		if ref, ok := root.properties.lookup("server_options"); ok && !ref.clear && ref.value.Type() == types.TYPE_OBJ {
			options := s.load(ref.value.Obj())
			if validLiveObject(options) && !options.anonymous {
				if prop, ok := options.properties.lookup(name); ok && !prop.clear &&
					(prop.value.Type() == types.TYPE_INT || prop.value.Type() == types.TYPE_FLOAT) {
					slot.Store(&directOption{root, options, prop.value})
					return prop.value, true
				}
			}
		}
	}
	return types.Value{}, false
}
