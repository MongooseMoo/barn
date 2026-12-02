//go:build aspell && cgo

package builtins

/*
#cgo LDFLAGS: -laspell
#include <aspell.h>
#include <stdlib.h>
*/
import "C"

import (
	"math"
	"sync"
	"unsafe"

	"github.com/MongooseMoo/barn/types"
)

var aspellProvider = sync.OnceValue(func() BuiltinFunc {
	config := C.new_aspell_config()
	defer C.delete_aspell_config(config)
	if !setAspellOption(config, "lang", "en_US") || !setAspellOption(config, "encoding", "utf-8") {
		return nil
	}
	result := C.new_aspell_speller(config)
	if C.aspell_error_number(result) != 0 {
		C.delete_aspell_can_have_error(result)
		return nil
	}
	// The catalog and its registries share this process-lifetime speller.
	speller := C.to_aspell_speller(result)
	var mu sync.Mutex
	return func(_ *Execution, args []types.Value) types.Result {
		word := args[0].Str()
		if len(word) > math.MaxInt32 {
			return types.Err(types.E_INVARG)
		}
		input := C.CString(word)
		defer C.free(unsafe.Pointer(input))
		size := C.int(len(word))
		// The suggestion list remains owned by the speller until its next call.
		mu.Lock()
		defer mu.Unlock()
		switch C.aspell_speller_check(speller, input, size) {
		case 1:
			return types.Ok(types.NewInt(1))
		case 0:
			words := C.aspell_speller_suggest(speller, input, size)
			if words == nil {
				return types.Err(types.E_INVARG)
			}
			elements := C.aspell_word_list_elements(words)
			defer C.delete_aspell_string_enumeration(elements)
			suggestions := make([]types.Value, 0, int(C.aspell_word_list_size(words)))
			for next := C.aspell_string_enumeration_next(elements); next != nil; next = C.aspell_string_enumeration_next(elements) {
				suggestions = append(suggestions, types.NewStr(C.GoString(next)))
			}
			return types.Ok(types.NewList(suggestions))
		default:
			return types.Err(types.E_INVARG)
		}
	}
})

func setAspellOption(config *C.AspellConfig, key, value string) bool {
	cKey, cValue := C.CString(key), C.CString(value)
	defer C.free(unsafe.Pointer(cKey))
	defer C.free(unsafe.Pointer(cValue))
	return C.aspell_config_replace(config, cKey, cValue) != 0
}
