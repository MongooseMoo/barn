package format

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestVMFrameMetadataCallerVersions(t *testing.T) {
	frame := task.VMFrameSnapshot{
		Program: bytecode.Program{Code: []byte{byte(bytecode.OP_RETURN_NONE)}},
		Caller:  42,
	}
	for _, metadata := range []types.Value{legacyVMFrameMetadata(frame), vmFrameMetadata(frame)} {
		decoded, err := decodeVMFrameMetadata(metadata, 0)
		if err != nil || decoded.Caller != frame.Caller || decoded.CallerValue != nil {
			t.Fatalf("numbered caller for %s = %d, %v, error %v", metadata.Get(1).Str(), decoded.Caller, decoded.CallerValue, err)
		}
	}
	caller := types.NewStr("caller")
	frame.CallerValue = &caller
	metadata := vmFrameMetadata(frame)
	decoded, err := decodeVMFrameMetadata(metadata, 0)
	if err != nil || decoded.Caller != frame.Caller || decoded.CallerValue == nil || !decoded.CallerValue.Equal(caller) {
		t.Fatalf("typed caller = %d, %v, error %v", decoded.Caller, decoded.CallerValue, err)
	}
	fields := metadata.Elements()
	if _, err := decodeVMFrameMetadata(types.NewList(fields[:len(fields)-1]), 0); err == nil {
		t.Fatal("v3 metadata accepted without its typed caller")
	}
	for _, invalid := range []types.Value{types.NewObj(42), types.None, types.Unbound} {
		fields[len(fields)-1] = invalid
		if _, err := decodeVMFrameMetadata(types.NewList(fields), 0); err == nil {
			t.Fatalf("v3 metadata accepted invalid typed caller %v", invalid)
		}
	}
}
