package format

import (
	"bufio"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
)

// anonymousSection is a v17 anonymous-objects section holding one object
// saved under id.
func anonymousSection(id int64) string {
	return "1\n#" + strconv.FormatInt(id, 10) + "\nanon\n0\n0\n1\n-1\n10\n0\n4\n0\n1\n-1\n4\n0\n0\n0\n0\n0\n"
}

func TestReadAnonymousObjectsRejectsIdsWithoutIdentity(t *testing.T) {
	for _, id := range []int64{-92, -1, math.MaxInt64 - int64(store.AnonymousIdentityBase) + 1, math.MaxInt64} {
		t.Run(strconv.FormatInt(id, 10), func(t *testing.T) {
			db := &Database{Version: 17}
			err := db.readAnonymousObjects(bufio.NewReader(strings.NewReader(anonymousSection(id))))
			if err == nil || !strings.Contains(err.Error(), "invalid id") {
				t.Fatalf("readAnonymousObjects(#%d) = %v, want invalid id error", id, err)
			}
			if len(db.AnonymousObjs) != 0 {
				t.Fatalf("kept %d anonymous objects", len(db.AnonymousObjs))
			}
		})
	}
	for _, id := range []int64{0, 7, math.MaxInt64 - int64(store.AnonymousIdentityBase)} {
		t.Run("valid/"+strconv.FormatInt(id, 10), func(t *testing.T) {
			db := &Database{Version: 17}
			if err := db.readAnonymousObjects(bufio.NewReader(strings.NewReader(anonymousSection(id)))); err != nil {
				t.Fatal(err)
			}
			if len(db.AnonymousObjs) != 1 {
				t.Fatalf("got %d anonymous objects, want 1", len(db.AnonymousObjs))
			}
			if _, err := db.NewStoreFromDatabase(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestReadAnonymousObjectsRejectsDuplicateIds(t *testing.T) {
	// record is one anonymous object saved under id, without the batch
	// count or the section's closing 0.
	record := func(id int64) string {
		return strings.TrimSuffix(strings.TrimPrefix(anonymousSection(id), "1\n"), "0\n")
	}
	for name, section := range map[string]string{
		"same batch":  "2\n" + record(0) + record(0) + "0\n",
		"two batches": "1\n" + record(0) + "1\n" + record(0) + "0\n",
	} {
		t.Run(name, func(t *testing.T) {
			db := &Database{Version: 17}
			err := db.readAnonymousObjects(bufio.NewReader(strings.NewReader(section)))
			if err == nil || !strings.Contains(err.Error(), "duplicates id #0") {
				t.Fatalf("readAnonymousObjects = %v, want duplicate id error", err)
			}
		})
	}
	db := &Database{Version: 17}
	if err := db.readAnonymousObjects(bufio.NewReader(strings.NewReader("2\n" + record(0) + record(1) + "0\n"))); err != nil {
		t.Fatal(err)
	}
	if len(db.AnonymousObjs) != 2 {
		t.Fatalf("got %d anonymous objects, want 2", len(db.AnonymousObjs))
	}
	if _, err := db.NewStoreFromDatabase(); err != nil {
		t.Fatal(err)
	}
}
