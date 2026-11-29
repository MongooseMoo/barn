package types

import "strings"

// CommandVariableNames are inherited even by verbs that do not reference them.
var CommandVariableNames = [...]string{"argstr", "dobjstr", "iobjstr", "prepstr", "dobj", "iobj"}

// TypeConstants maps MOO type constant names to their integer values. Every
// activation binds them (Toast's eval_env.cc fill_in_rt_consts).
var TypeConstants = map[string]Value{
	"INT":   NewInt(int64(TYPE_INT)),
	"NUM":   NewInt(int64(TYPE_INT)), // alias for INT
	"OBJ":   NewInt(int64(TYPE_OBJ)),
	"STR":   NewInt(int64(TYPE_STR)),
	"ERR":   NewInt(int64(TYPE_ERR)),
	"LIST":  NewInt(int64(TYPE_LIST)),
	"FLOAT": NewInt(int64(TYPE_FLOAT)),
	"MAP":   NewInt(int64(TYPE_MAP)),
	"ANON":  NewInt(int64(TYPE_ANON)),
	"WAIF":  NewInt(int64(TYPE_WAIF)),
	"BOOL":  NewInt(int64(TYPE_BOOL)),
}

// BuiltinVariableNames are the variables Toast binds in every activation,
// spelled and ordered as its sym_table.cc new_builtin_names does.
var BuiltinVariableNames = [...]string{
	"NUM", "OBJ", "STR", "LIST", "ERR", "player", "this", "caller", "verb", "args",
	"argstr", "dobj", "dobjstr", "prepstr", "iobj", "iobjstr",
	"INT", "FLOAT", "MAP", "ANON", "WAIF", "BOOL", "true", "false",
}

// FrameBuiltins holds an activation's values for the built-in variables its
// program does not name; those live outside the frame's locals.
type FrameBuiltins struct {
	This, Player, Caller, Verb Value
	Args                       []Value
	Command                    [6]Value // CommandVariableNames order
}

// Value returns the frame's value for the built-in variable name.
func (builtins *FrameBuiltins) Value(name string) Value {
	switch name {
	case "this":
		return builtins.This
	case "player":
		return builtins.Player
	case "caller":
		return builtins.Caller
	case "verb":
		return builtins.Verb
	case "args":
		return NewList(builtins.Args)
	case "true":
		return NewBool(true)
	case "false":
		return NewBool(false)
	}
	for index, command := range CommandVariableNames {
		if command == name {
			return builtins.Command[index]
		}
	}
	return TypeConstants[name]
}

// RuntimeVariableName is the key Toast's make_rt_var_map gives the variable
// spelled name: the built-in spelling for a built-in variable (Toast binds
// every spelling of one to its built-in slot), and name itself otherwise.
func RuntimeVariableName(name string) string {
	for _, builtin := range BuiltinVariableNames {
		if strings.EqualFold(builtin, name) {
			return builtin
		}
	}
	return name
}

// RuntimeVariableSnapshot retains locals without constructing a MOO map.
// Names belong to an immutable program; Values are owned by this snapshot.
// Builtins, when set, supplies the built-in variables Names lacks. Cleared,
// when set, names the variables Toast holds unbound at the activation's call
// (its OP_PUSH_CLEAR has unbound them); it is asked only when the map is built.
type RuntimeVariableSnapshot struct {
	Names    []string
	Values   []Value
	Builtins *FrameBuiltins
	Cleared  func() []string
}

// ToMap is the activation's variables as Toast's make_rt_var_map gives them:
// every bound variable, built-in variables under their built-in spelling.
func (snapshot *RuntimeVariableSnapshot) ToMap() Value {
	pairs := make([][2]Value, 0, len(snapshot.Names)+len(BuiltinVariableNames))
	var cleared []string
	if snapshot.Cleared != nil {
		cleared = snapshot.Cleared()
	}
	isCleared := func(name string) bool {
		for _, clearedName := range cleared {
			if strings.EqualFold(clearedName, name) {
				return true
			}
		}
		return false
	}
	var named [len(BuiltinVariableNames)]bool
	for i, name := range snapshot.Names {
		if i >= len(snapshot.Values) || snapshot.Values[i].IsUnbound() || isCleared(name) {
			continue
		}
		for index, builtin := range BuiltinVariableNames {
			if strings.EqualFold(builtin, name) {
				name, named[index] = builtin, true
				break
			}
		}
		pairs = append(pairs, [2]Value{NewStr(name), snapshot.Values[i]})
	}
	if snapshot.Builtins != nil {
		for index, builtin := range BuiltinVariableNames {
			if !named[index] && !isCleared(builtin) {
				pairs = append(pairs, [2]Value{NewStr(builtin), snapshot.Builtins.Value(builtin)})
			}
		}
	}
	return NewMap(pairs)
}

// RuntimeVariableMap materializes captured locals only for an observing caller.
func (frame *ActivationFrame) RuntimeVariableMap() Value {
	if frame.RuntimeVariableSnapshot != nil {
		return frame.RuntimeVariableSnapshot.ToMap()
	}
	if frame.RuntimeVariables.Type() == TYPE_MAP {
		return frame.RuntimeVariables
	}
	return NewEmptyMap()
}
