package format

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func checkpointBufferFixture(tb testing.TB, count int) store.Snapshot {
	tb.Helper()
	s := store.NewStore()
	for i := 0; i < count; i++ {
		id := types.ObjID(i)
		object := store.NewObjectBuilder(id)
		object.SetName(fmt.Sprintf("record %d", id))
		object.SetLocation(types.ObjNothing)
		if err := s.Add(object.Build()); err != nil {
			tb.Fatal(err)
		}
		size := 40
		switch {
		case i%32 == 0:
			size = 96 * 1024
		case i%4 == 0:
			size = 8 * 1024
		}
		tx := s.DirectTxn()
		if err := tx.DefineProperty(id, "body", store.NewProperty(types.NewStr(strings.Repeat("x", size)), 0, store.PropRead, false, true)); err != types.E_NONE {
			tb.Fatal(err)
		}
		code := []string{"return 1;"}
		if i%16 == 0 {
			code = []string{`return "` + strings.Repeat("a", 12*1024) + `";`}
		}
		if _, err := s.AddVerb(id, store.NewVerb([]string{"sample"}, 0, store.VerbRead,
			store.VerbArgs{This: "none", Prep: "none", That: "none"}, code)); err != types.E_NONE {
			tb.Fatal(err)
		}
	}
	return s.Snapshot()
}

type checkpointCountedFile struct {
	file          *os.File
	reads, writes int
}

func (f *checkpointCountedFile) Read(p []byte) (int, error) {
	f.reads++
	return f.file.Read(p)
}

func (f *checkpointCountedFile) Write(p []byte) (int, error) {
	f.writes++
	return f.file.Write(p)
}

func TestCheckpointBufferPreservesBytesAndValues(t *testing.T) {
	snapshot := checkpointBufferFixture(t, 8)
	var legacy bytes.Buffer
	writer := NewWriter(&legacy, snapshot)
	writer.w = bufio.NewWriterSize(&legacy, 4*1024)
	if err := writer.WriteDatabase(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	target := &checkpointCountedFile{file: file}
	err = NewWriter(target, snapshot).WriteDatabase()
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write = %v, close = %v", err, closeErr)
	}
	if target.writes != 1 {
		t.Errorf("checkpoint used %d file writes, want one", target.writes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, legacy.Bytes()) {
		t.Fatal("checkpoint bytes differ from the 4 KiB writer")
	}
	db, err := LoadDatabaseReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	object := db.Objects[0]
	if got, ok := object.Property("body"); !ok || got.Value.Str() != strings.Repeat("x", 96*1024) {
		t.Fatal("long property value changed on reload")
	}
	if code, ok := object.VerbCodeByIndex(0); !ok || len(code) != 1 || code[0] != `return "`+strings.Repeat("a", 12*1024)+`";` {
		t.Fatal("long verb source changed on reload")
	}
}

func BenchmarkCheckpointBufferSizes(b *testing.B) {
	snapshot := checkpointBufferFixture(b, 256)
	path := filepath.Join(b.TempDir(), "checkpoint.db")
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	defer file.Close()
	if err := NewWriter(file, snapshot).WriteDatabase(); err != nil {
		b.Fatal(err)
	}
	info, err := file.Stat()
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{4 * 1024, 64 * 1024, 256 * 1024} {
		b.Run(fmt.Sprintf("Read/%dKiB", size/1024), func(b *testing.B) {
			counted := &checkpointCountedFile{file: file}
			b.SetBytes(info.Size())
			b.ReportAllocs()
			for b.Loop() {
				if _, err := file.Seek(0, 0); err != nil {
					b.Fatal(err)
				}
				if _, err := parseDatabaseWithWaifIdentities(bufio.NewReaderSize(counted, size), nil); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(counted.reads)/float64(b.N), "file-reads/op")
		})
		b.Run(fmt.Sprintf("Write/%dKiB", size/1024), func(b *testing.B) {
			counted := &checkpointCountedFile{file: file}
			b.SetBytes(info.Size())
			b.ReportAllocs()
			for b.Loop() {
				if _, err := file.Seek(0, 0); err != nil {
					b.Fatal(err)
				}
				writer := &Writer{w: bufio.NewWriterSize(counted, size), snapshot: snapshot}
				if err := writer.WriteDatabase(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(counted.writes)/float64(b.N), "file-writes/op")
		})
	}
}
