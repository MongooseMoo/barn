package format

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// TestDecodeVMFrameMetadataRejectsMalformedFields replaces each field the
// decoder reads element by element with a value of the wrong shape. A database
// file supplies these values, so each must be an error, never a panic.
func TestDecodeVMFrameMetadataRejectsMalformedFields(t *testing.T) {
	snapshot := task.VMFrameSnapshot{
		Program: bytecode.Program{
			Code:      []byte{byte(bytecode.OP_RETURN_NONE)},
			VarNames:  []string{"x"},
			NumLocals: 1,
			LineInfo:  []bytecode.LineEntry{{StartIP: 0, Line: 1}},
		},
		MoveContinuation: &task.MoveContinuationSnapshot{Stage: 1, Position: 2},
		RecycleContinuation: &task.RecycleContinuationSnapshot{
			OldParents:  []types.ObjID{1},
			OldChildren: []types.ObjID{2},
			OldContents: []types.ObjID{3},
			OldLocation: 4,
		},
	}
	base := legacyVMFrameMetadata(snapshot)
	if _, err := decodeVMFrameMetadata(base, 0); err != nil {
		t.Fatalf("base metadata: %v", err)
	}
	str := types.NewStr("ab")
	list := func(values ...types.Value) types.Value { return types.NewList(values) }
	zero := types.NewInt(0)
	obj := types.NewObj(1)
	handler := func(kind, start, end, codes, variable, depth types.Value) types.Value {
		return list(list(kind, start, end, codes, variable, depth))
	}
	tests := []struct {
		name  string
		field int
		value types.Value
	}{
		{"code string", 2, str},
		{"code map", 2, types.NewEmptyMap()},
		{"code element not integer", 2, list(str)},
		{"constants string", 3, str},
		{"names string", 4, str},
		{"name not string", 4, list(zero)},
		{"line info string", 5, str},
		{"line entry short", 5, list(list(zero))},
		{"line start not integer", 5, list(list(str, zero))},
		{"line number not integer", 5, list(list(zero, str))},
		{"number of locals not integer", 6, str},
		{"handlers string", 7, str},
		{"handler short", 7, list(list(zero, zero, zero))},
		{"handler codes string", 7, list(list(zero, zero, zero, str, zero, zero))},
		{"handler kind not integer", 7, handler(str, zero, zero, list(), zero, zero)},
		{"handler start not integer", 7, handler(zero, str, zero, list(), zero, zero)},
		{"handler end not integer", 7, handler(zero, zero, str, list(), zero, zero)},
		{"handler code not integer", 7, handler(zero, zero, zero, list(str), zero, zero)},
		{"handler variable not integer", 7, handler(zero, zero, zero, list(), str, zero)},
		{"handler depth not integer", 7, handler(zero, zero, zero, list(), zero, str)},
		{"pending error code not integer", 8, list(zero, str, zero)},
		{"flags string", 9, str},
		{"flags short", 9, list(zero)},
		{"caller not object ID", 10, str},
		{"arguments string", 11, str},
		{"saved this not object ID", 12, str},
		{"verb not string", 14, zero},
		{"saved programmer not object ID", 15, str},
		{"move stage not integer", 16, list(str, obj, obj, obj, zero, zero)},
		{"move position not integer", 16, list(zero, obj, obj, obj, str, zero)},
		{"recycle ids string", 18, list(obj, str, list(), list(), obj)},
		{"recycle parent not object ID", 18, list(obj, list(str), list(), list(), obj)},
		{"recycle child not object ID", 18, list(obj, list(), list(str), list(), obj)},
		{"recycle content not object ID", 18, list(obj, list(), list(), list(str), obj)},
		{"recycle location not object ID", 18, list(obj, list(), list(), list(), str)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fields := append([]types.Value(nil), base.Elements()...)
			fields[test.field-1] = test.value
			if _, err := decodeVMFrameMetadata(types.NewList(fields), 0); err == nil {
				t.Fatalf("accepted field %d = %v", test.field, test.value)
			}
		})
	}

	// A v2 frame: the same later fields sit four elements earlier, and
	// element 2 is the program identity {fork, native, fingerprint}.
	current := vmFrameMetadata(snapshot)
	if _, err := decodeVMFrameMetadata(current, 0); err != nil {
		t.Fatalf("v2 base metadata: %v", err)
	}
	fingerprint := current.Get(2).Get(3)
	for _, test := range tests {
		if test.field < 7 {
			continue
		}
		fields := append([]types.Value(nil), current.Elements()...)
		fields[test.field-5] = test.value
		if _, err := decodeVMFrameMetadata(types.NewList(fields), 0); err == nil {
			t.Errorf("v2 %s: accepted field %d = %v", test.name, test.field, test.value)
		}
	}
	for name, identity := range map[string]types.Value{
		"identity string":   str,
		"identity short":    list(zero, list()),
		"fork negative":     list(types.NewInt(-1), list(), fingerprint),
		"fork string":       list(str, list(), fingerprint),
		"native short":      list(zero, list(zero), fingerprint),
		"native string":     list(zero, list(str, zero), fingerprint),
		"native vector low": list(zero, list(types.NewInt(-2), zero), fingerprint),
		"fingerprint hex":   list(zero, list(), types.NewStr("zz")),
		"fingerprint short": list(zero, list(), types.NewStr("00")),
	} {
		fields := append([]types.Value(nil), current.Elements()...)
		fields[1] = identity
		if _, err := decodeVMFrameMetadata(types.NewList(fields), 0); err == nil {
			t.Errorf("v2 %s: accepted identity %v", name, identity)
		}
	}
	if _, err := decodeVMFrameMetadata(types.NewList(current.Elements()[:len(current.Elements())-1]), 0); err == nil {
		t.Error("accepted a v2 frame missing its last element")
	}
}
