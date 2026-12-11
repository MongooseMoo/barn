// Package moonames defines names shared by the MOO frontend and runtime.
package moonames

import "strings"

// BuiltinVariables are the variables Toast binds in every activation,
// spelled and ordered as its sym_table.cc new_builtin_names does.
var BuiltinVariables = [...]string{
	"NUM", "OBJ", "STR", "LIST", "ERR", "player", "this", "caller", "verb", "args",
	"argstr", "dobj", "dobjstr", "prepstr", "iobj", "iobjstr",
	"INT", "FLOAT", "MAP", "ANON", "WAIF", "BOOL", "true", "false",
}

var builtinVariableSpellings = func() map[string]string {
	spellings := make(map[string]string, len(BuiltinVariables))
	for _, name := range BuiltinVariables {
		spellings[strings.ToUpper(name)] = name
	}
	return spellings
}()

// BuiltinVariableSpelling reports the spelling for an uppercase variable key.
func BuiltinVariableSpelling(key string) string { return builtinVariableSpellings[key] }
