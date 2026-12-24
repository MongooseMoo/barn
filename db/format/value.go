package format

import (
	"bufio"
	"bytes"
	"errors"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// EncodeValue returns value as the database file holds it. A WAIF or anonymous
// object has a meaning only within one file, so a value with one is refused.
func EncodeValue(value types.Value) ([]byte, error) {
	if value.MayHoldFinalizable() {
		return nil, errors.New("value holds a WAIF or an anonymous object")
	}
	var text bytes.Buffer
	w := NewWriter(&text, store.Snapshot{})
	if err := w.writeValue(value); err != nil {
		return nil, err
	}
	err := w.Flush()
	return text.Bytes(), err
}

// DecodeValue reads what EncodeValue returned.
func DecodeValue(text []byte) (types.Value, error) {
	return (&Database{Version: 17}).readValue(bufio.NewReader(bytes.NewReader(text)))
}
