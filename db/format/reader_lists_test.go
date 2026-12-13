package format

import (
	"bufio"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// listText is the database text of a list of the ints 0 to count-1.
func listText(count int) string {
	var text strings.Builder
	text.WriteString("4\n" + strconv.Itoa(count) + "\n")
	for i := 0; i < count; i++ {
		text.WriteString("0\n" + strconv.Itoa(i) + "\n")
	}
	return text.String()
}

func TestReadValueListsCarryNoSpareCapacity(t *testing.T) {
	for _, count := range []int{1, 2, 3, 5, 33, maxTrustedCount, maxTrustedCount + 1, 3 * maxTrustedCount} {
		database := &Database{Version: 17}
		value, err := database.readValue(bufio.NewReader(strings.NewReader(listText(count))))
		if err != nil {
			t.Fatalf("list of %d: %v", count, err)
		}
		elements := value.Elements()
		if len(elements) != count {
			t.Fatalf("list of %d read as %d elements", count, len(elements))
		}
		if cap(elements) != len(elements) {
			t.Errorf("list of %d holds capacity for %d", count, cap(elements))
		}
		for i, element := range elements {
			if element.Int() != int64(i) {
				t.Fatalf("list of %d: element %d = %v", count, i, element)
			}
		}
	}
}

func TestReadShortCheckpointValuesAllocation(t *testing.T) {
	database := &Database{Version: 17}
	for _, tc := range []struct {
		name, input string
		want        types.Value
		allocs      float64
	}{
		{"float", "9\n\u2003-0.0\r\n", types.NewFloat(math.Copysign(0, -1)), 0},
		{"singleton", listText(1), types.NewSingletonList(types.NewInt(0)), 1},
		{"pair", listText(2), types.NewList2(types.NewInt(0), types.NewInt(1)), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var source strings.Reader
			reader := bufio.NewReader(&source)
			allocs := testing.AllocsPerRun(20, func() {
				source.Reset(tc.input)
				reader.Reset(&source)
				value, err := database.readValue(reader)
				if err != nil || !value.Identical(tc.want) {
					t.Fatalf("read value = %v, %v; want %v", value, err, tc.want)
				}
			})
			if allocs != tc.allocs {
				t.Fatalf("read %s allocated %.0f times, want %.0f", tc.name, allocs, tc.allocs)
			}
		})
	}
}

func TestReadCheckpointFloatPhysicalLinesAndErrors(t *testing.T) {
	database := &Database{Version: 17}
	reader := bufio.NewReaderSize(strings.NewReader("9\nbad-float\n"), 16)
	_, err := database.readValue(reader)
	var numberError *strconv.NumError
	if !errors.As(err, &numberError) {
		t.Fatalf("invalid float returned %v, want strconv.NumError", err)
	}
	reader.Reset(strings.NewReader("9\n" + strings.Repeat(" ", 128) + "3.25\r\n"))
	value, err := database.readValue(reader)
	if err != nil || !value.Identical(types.NewFloat(3.25)) {
		t.Fatalf("long float line returned %v, %v", value, err)
	}
	if numberError.Num != "bad-float" {
		t.Fatalf("float error text changed after buffer reuse: %q", numberError.Num)
	}
	reader.Reset(strings.NewReader("9\n3.25"))
	if _, err := database.readValue(reader); !errors.Is(err, io.EOF) {
		t.Fatalf("unterminated float returned %v, want EOF", err)
	}
	reader.Reset(strings.NewReader("4\n2\n0\n7\n"))
	if _, err := database.readValue(reader); !errors.Is(err, io.EOF) || !strings.HasPrefix(err.Error(), "read list element 1 of 2:") {
		t.Fatalf("truncated pair returned %v, want second-element EOF", err)
	}
}

func BenchmarkReadCheckpointValues(b *testing.B) {
	database := &Database{Version: 17}
	for _, tc := range []struct{ name, input string }{
		{"float", "9\n12346.78901234567\n"},
		{"one_element_list", listText(1)},
		{"two_element_list", listText(2)},
		{"ten_element_list", listText(10)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var source strings.Reader
			reader := bufio.NewReader(&source)
			b.ReportAllocs()
			for b.Loop() {
				source.Reset(tc.input)
				reader.Reset(&source)
				if _, err := database.readValue(reader); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestReadValueDoesNotAllocateATruncatedListsClaimedLength(t *testing.T) {
	database := &Database{Version: 17}
	_, err := database.readValue(bufio.NewReader(strings.NewReader("4\n1000000000000\n0\n7\n")))
	if err == nil {
		t.Fatal("a list cut short after one element was read without error")
	}
}

func TestReadValueSharesEmptyListsAndMaps(t *testing.T) {
	database := &Database{Version: 17}
	stream := bufio.NewReader(strings.NewReader("4\n0\n4\n0\n10\n0\n10\n0\n"))

	var values []types.Value
	for i := 0; i < 4; i++ {
		value, err := database.readValue(stream)
		if err != nil {
			t.Fatalf("value %d: %v", i, err)
		}
		values = append(values, value)
	}
	if values[0].Type() != types.TYPE_LIST || values[0].Len() != 0 || values[1].Len() != 0 {
		t.Fatalf("empty lists read as %v and %v", values[0], values[1])
	}
	if values[2].Type() != types.TYPE_MAP || values[2].Len() != 0 || values[3].Len() != 0 {
		t.Fatalf("empty maps read as %v and %v", values[2], values[3])
	}

	// Building on one loaded empty value must leave the others empty.
	grownList := values[0].Append(types.NewInt(1))
	grownMap := values[2].MapSet(types.NewStr("k"), types.NewInt(1))
	if grownList.Len() != 1 || grownMap.Len() != 1 {
		t.Fatalf("append and set on loaded empties gave %v and %v", grownList, grownMap)
	}
	if values[0].Len() != 0 || values[1].Len() != 0 || values[2].Len() != 0 || values[3].Len() != 0 {
		t.Fatalf("a loaded empty value changed: %v %v %v %v", values[0], values[1], values[2], values[3])
	}
}
