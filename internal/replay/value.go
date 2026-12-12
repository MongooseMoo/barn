package replay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"

	"github.com/MongooseMoo/barn/types"
)

// Value is the lossless bundle encoding of a MOO value which needs no
// identity table. String bytes and float bits are preserved exactly.
type Value struct {
	types.Value
}

type valueWire struct {
	Kind   string      `json:"kind"`
	Number int64       `json:"number,omitempty"`
	Bytes  []byte      `json:"bytes,omitempty"`
	Items  []valueWire `json:"items,omitempty"`
	Pairs  []valuePair `json:"pairs,omitempty"`
}

type valuePair struct {
	Key  *valueWire `json:"key"`
	Item *valueWire `json:"item"`
}

const valueDepthLimit = 256

func (v Value) MarshalJSON() ([]byte, error) {
	wire, err := encodeValue(v.Value, 0)
	if err != nil {
		return nil, err
	}
	return json.Marshal(wire)
}

func encodeValue(v types.Value, depth int) (valueWire, error) {
	if depth > valueDepthLimit {
		return valueWire{}, fmt.Errorf("replay value nesting exceeds %d", valueDepthLimit)
	}
	if v.IsNone() {
		return valueWire{Kind: "none"}, nil
	}
	if v.IsUnbound() {
		return valueWire{}, fmt.Errorf("unbound replay value")
	}
	switch v.Type() {
	case types.TYPE_INT:
		return valueWire{Kind: "integer", Number: v.Int()}, nil
	case types.TYPE_OBJ:
		return valueWire{Kind: "object", Number: int64(v.Obj())}, nil
	case types.TYPE_ERR:
		return valueWire{Kind: "error", Number: int64(v.ErrCode())}, nil
	case types.TYPE_BOOL:
		wire := valueWire{Kind: "boolean"}
		if v.Bool() {
			wire.Number = 1
		}
		return wire, nil
	case types.TYPE_FLOAT:
		return valueWire{Kind: "float", Number: int64(math.Float64bits(v.Float()))}, nil
	case types.TYPE_STR:
		return valueWire{Kind: "string", Bytes: []byte(v.Str())}, nil
	case types.TYPE_LIST:
		wire := valueWire{Kind: "list", Items: make([]valueWire, v.Len())}
		for i := range wire.Items {
			item, err := encodeValue(v.Get(i+1), depth+1)
			if err != nil {
				return valueWire{}, err
			}
			wire.Items[i] = item
		}
		return wire, nil
	case types.TYPE_MAP:
		wire := valueWire{Kind: "map", Pairs: make([]valuePair, 0, v.Len())}
		for _, pair := range v.PairsInInsertionOrder() {
			key, err := encodeValue(pair[0], depth+1)
			if err != nil {
				return valueWire{}, err
			}
			item, err := encodeValue(pair[1], depth+1)
			if err != nil {
				return valueWire{}, err
			}
			wire.Pairs = append(wire.Pairs, valuePair{Key: &key, Item: &item})
		}
		return wire, nil
	default:
		return valueWire{}, fmt.Errorf("unsupported replay value type %d", v.Type())
	}
}

func (v *Value) UnmarshalJSON(data []byte) error {
	var wire valueWire
	if err := decodeStrictJSON(data, &wire); err != nil {
		return err
	}
	value, err := wire.decode(0)
	if err == nil {
		v.Value = value
	}
	return err
}

func (w valueWire) decode(depth int) (types.Value, error) {
	if depth > valueDepthLimit {
		return types.None, fmt.Errorf("replay value nesting exceeds %d", valueDepthLimit)
	}
	if (w.Bytes != nil && w.Kind != "string") || (w.Items != nil && w.Kind != "list") ||
		(w.Pairs != nil && w.Kind != "map") {
		return types.None, fmt.Errorf("unexpected payload for replay %q", w.Kind)
	}
	switch w.Kind {
	case "integer":
		return types.NewInt(w.Number), nil
	case "object":
		return types.NewObj(types.ObjID(w.Number)), nil
	case "error":
		code := types.ErrorCode(w.Number)
		if int64(code) != w.Number {
			break
		}
		return types.NewErr(code), nil
	case "boolean":
		if w.Number == 0 || w.Number == 1 {
			return types.NewBool(w.Number == 1), nil
		}
	case "float":
		return types.NewFloat(math.Float64frombits(uint64(w.Number))), nil
	case "none", "string", "list", "map":
		if w.Number != 0 {
			break
		}
		return w.decodeAggregate(depth)
	}
	return types.None, fmt.Errorf("invalid replay value %q", w.Kind)
}

func (w valueWire) decodeAggregate(depth int) (types.Value, error) {
	switch w.Kind {
	case "none":
		return types.None, nil
	case "string":
		return types.NewStr(string(w.Bytes)), nil
	case "list":
		values := make([]types.Value, len(w.Items))
		for i, item := range w.Items {
			value, err := item.decode(depth + 1)
			if err != nil {
				return types.None, err
			}
			values[i] = value
		}
		return types.NewList(values), nil
	default:
		result := types.NewEmptyMap()
		for _, pair := range w.Pairs {
			if pair.Key == nil || pair.Item == nil {
				return types.None, fmt.Errorf("incomplete replay map entry")
			}
			key, err := pair.Key.decode(depth + 1)
			if err != nil {
				return types.None, err
			}
			if !types.IsValidMapKey(key) {
				return types.None, fmt.Errorf("invalid replay map key")
			}
			if _, exists := result.MapGet(key); exists {
				return types.None, fmt.Errorf("duplicate replay map key")
			}
			item, err := pair.Item.decode(depth + 1)
			if err != nil {
				return types.None, err
			}
			result = result.MapSet(key, item)
		}
		return result, nil
	}
}

func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return fmt.Errorf("unexpected trailing replay data")
	}
	return nil
}
