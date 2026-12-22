package format

import (
	"bufio"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestReadValueSharesEqualStringsWithinALoad(t *testing.T) {
	database := &Database{Version: 17}
	stream := bufio.NewReader(strings.NewReader("2\nlamp\n2\nlamp\n2\ndesk\n2\n\n2\nlamp\n"))
	want := []string{"lamp", "lamp", "desk", "", "lamp"}
	seen := make(map[string]types.Value)

	for i, text := range want {
		value, err := database.readValue(stream)
		if err != nil {
			t.Fatalf("value %d: %v", i, err)
		}
		if !value.Identical(types.NewStr(text)) {
			t.Fatalf("value %d = %v, want %q", i, value, text)
		}
		// Identical compares contents; this requirement is sharing the payload.
		if first, ok := seen[text]; ok && value != first {
			t.Fatalf("value %d did not reuse the loaded %q representation", i, text)
		}
		seen[text] = value
	}

	if got := database.loadedStrings.distinct(); got != 3 {
		t.Fatalf("distinct strings remembered = %d, want 3 (lamp, desk and the empty string)", got)
	}
}

func TestLoadedStrBytesDoesNotMixDifferentStrings(t *testing.T) {
	database := &Database{}

	first := database.loadedStrBytes([]byte("Lamp"))
	second := database.loadedStrBytes([]byte("lamp"))

	if !first.Identical(types.NewStr("Lamp")) || !second.Identical(types.NewStr("lamp")) {
		t.Fatalf("loadedStrBytes folded case: %v, %v", first, second)
	}
}
