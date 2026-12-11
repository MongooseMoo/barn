package replay

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestPlainValueBundleRoundTrip(t *testing.T) {
	entries := types.NewEmptyMap().
		MapSet(types.NewStr("Object"), types.NewObj(5)).
		MapSet(types.NewInt(3), types.NewStr("raw\xff\x00\n"))
	want := types.NewList([]types.Value{
		entries, types.NewFloat(math.Copysign(0, -1)), types.NewBool(true),
		types.NewErr(types.E_PROPNF), types.None,
	})
	raw, err := json.Marshal(Value{Value: want})
	if err != nil {
		t.Fatal(err)
	}
	var got Value
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Value.Identical(want) {
		t.Fatalf("round trip changed value: got %v, want %v", got.Value, want)
	}
}

func TestRejectMalformedPlainReplayValues(t *testing.T) {
	for _, input := range []string{
		`{"kind":"number","number":1}`,
		`{"kind":"boolean","number":2}`,
		`{"kind":"string","items":[{"kind":"integer"}]}`,
		`{"kind":"map","pairs":[{"key":{"kind":"integer"}}]}`,
	} {
		var got Value
		if err := json.Unmarshal([]byte(input), &got); err == nil {
			t.Errorf("accepted invalid input %s", input)
		}
	}
	if _, err := json.Marshal(Value{Value: types.NewAnon(20)}); err == nil {
		t.Fatal("accepted an anonymous value")
	}
}
