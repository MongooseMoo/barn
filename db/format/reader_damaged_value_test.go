package format

import (
	"bufio"
	"math"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's dbio_read_num, dbio_read_float and dbio_read_var log a damaged value
// and go on (db_io.cc), so a damaged value does not keep the server from
// starting.
func TestReadValueGoesOnPastADamagedValue(t *testing.T) {
	five := types.NewInt(5)
	for _, tc := range []struct {
		name, text string
		want       types.Value
	}{
		{"int without digits", "0\nabc\n", types.NewInt(0)},
		{"int with a tail", "0\n12x\n", types.NewInt(12)},
		{"negative int with a tail", "0\n-12 3\n", types.NewInt(-12)},
		{"empty int", "0\n\n", types.NewInt(0)},
		{"int too large", "0\n99999999999999999999\n", types.NewInt(math.MaxInt64)},
		{"int too small", "0\n-99999999999999999999\n", types.NewInt(math.MinInt64)},
		{"object", "1\n7x\n", types.NewObj(7)},
		{"error", "3\n3x\n", types.NewErr(types.E_PERM)},
		{"bool", "14\nabc\n", types.NewBool(false)},
		{"float without digits", "9\nabc\n", types.NewFloat(0)},
		{"float with a tail", "9\n1.5e1x\n", types.NewFloat(15)},
		{"float too large", "9\n1e999\n", types.NewFloat(math.Inf(1))},
		{"unknown type", "55\n", types.NewInt(0)},
		{"prehistoric none", "-1\n", types.NewInt(0)},
		{"type without digits", "x\n9\n", types.NewInt(9)},
		{"iterator", "11\n2\nkey\n", types.NewStr("key")},
		{"iterator of an iterator", "11\n11\n0\n3\n", types.NewInt(3)},
		{"list count with a tail", "4\n2x\n0\n1\n0\n2\n", types.NewList2(types.NewInt(1), types.NewInt(2))},
		{"inside a list", "4\n3\n55\n0\nabc\n0\n2\n", types.NewList([]types.Value{types.NewInt(0), types.NewInt(0), types.NewInt(2)})},
		{"inside a map", "10\n1\n0\n1x\n55\n", types.NewMap([][2]types.Value{{types.NewInt(1), types.NewInt(0)}})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader(tc.text + "0\n5\n"))
			database := &Database{Version: 17}
			got, err := database.readValue(r)
			if err != nil || !got.Identical(tc.want) {
				t.Fatalf("read %v, %v; want %v", got, err, tc.want)
			}
			if next, err := database.readValue(r); err != nil || !next.Identical(five) {
				t.Fatalf("the value after it = %v, %v", next, err)
			}
		})
	}
}

// What follows a list whose count is no number at all cannot be placed.
func TestReadValueRefusesACountWithoutDigits(t *testing.T) {
	for _, text := range []string{"4\nabc\n", "10\n\n"} {
		if value, err := (&Database{Version: 17}).readValue(bufio.NewReader(strings.NewReader(text))); err == nil {
			t.Errorf("read %q as %v", text, value)
		}
	}
}
