package format

import (
	"errors"
	"hash/maphash"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sync/atomic"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// SavedText remembers where the last checkpoint holds the text of each object,
// so the next one can copy the text of objects that have not changed instead
// of encoding them. It holds no text and keeps no object alive. The zero value
// remembers nothing. Checkpoints of one output path may share a SavedText.
type SavedText struct {
	info os.FileInfo // the file runs describes
	seed maphash.Seed
	runs map[types.ObjID]savedRun
}

// savedRun is one objectRun as it stands in the file: its text from start to
// end, with its WAIFs in place.
type savedRun struct {
	start, end int64
	objects    []savedObject
	waifs      []savedWaif
}

// savedObject is an object whose text is run text [at, end), WAIFs left out.
type savedObject struct {
	id      types.ObjID
	state   store.ObjectState
	at, end int
	sum     uint64
}

// savedWaif is a WAIF that stands at offset at of the run text. It takes size
// bytes of the file.
type savedWaif struct {
	at, depth int
	size      int64
	identity  types.WaifIdentity
}

// Reuse makes this checkpoint copy unchanged objects from the one saved
// remembers, and saved remember this one once it is published. Call it before
// Serialize.
func (c *Checkpoint) Reuse(saved *SavedText) {
	// An isolation control may fault a row the last checkpoint wrote correctly.
	if isolationprobe.ActiveFault() == "" {
		c.saved = saved
	}
}

// objects counts the objects saved remembers.
func (saved *SavedText) objects() (n int) {
	for _, run := range saved.runs {
		n += len(run.objects)
	}
	return n
}

// open returns the file at path if it is still the one saved describes.
func (saved *SavedText) open(path string) *os.File {
	if len(saved.runs) == 0 {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("cannot reuse the last checkpoint", slog.Any("err", err))
		}
		return nil
	}
	if info, err := file.Stat(); err != nil || !sameCheckpointFile(info, saved.info) {
		_ = file.Close()
		return nil
	}
	return file
}

// textReuse is what a Writer needs to reuse saved text and to remember its own.
type textReuse struct {
	saved *SavedText
	file  *os.File // nil when nothing can be reused
	out   *countingWriter
	next  SavedText
	// reused counts the objects copied from the last checkpoint.
	reused atomic.Int64
}

func newTextReuse(saved *SavedText, file *os.File, out *countingWriter) *textReuse {
	return &textReuse{saved: saved, file: file, out: out,
		next: SavedText{seed: maphash.MakeSeed(), runs: make(map[types.ObjID]savedRun)}}
}

// countingWriter counts what is written through it.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// reusable is the text of a run as the last checkpoint holds it.
type reusable struct {
	run  savedRun
	text []byte
	seed maphash.Seed
}

// load reads the run that starts at slot first from the last checkpoint, if
// any of its objects is unchanged in snapshot. It returns nil if there is
// nothing to reuse; those objects are then encoded.
func (t *textReuse) load(first types.ObjID, snapshot store.Snapshot, buffer []byte) *reusable {
	if t.file == nil {
		return nil
	}
	run, ok := t.saved.runs[first]
	if !ok {
		return nil
	}
	unchanged := false
	for _, object := range run.objects {
		if state, ok := snapshot.ObjectState(object.id); ok && state == object.state {
			unchanged = true
			break
		}
	}
	if !unchanged {
		return nil
	}
	size := int(run.end - run.start)
	if cap(buffer) < size {
		buffer = make([]byte, size)
	}
	buffer = buffer[:size]
	if _, err := t.file.ReadAt(buffer, run.start); err != nil {
		slog.Warn("cannot reuse part of the last checkpoint", slog.Any("err", err))
		return nil
	}
	// Close the gaps the WAIFs leave.
	kept, from := 0, 0
	for _, waif := range run.waifs {
		n := waif.at - kept
		copy(buffer[kept:], buffer[from:from+n])
		kept += n
		from += n + int(waif.size)
	}
	kept += copy(buffer[kept:], buffer[from:])
	return &reusable{run: run, text: buffer[:kept], seed: t.saved.seed}
}

// object returns the text of object id and its WAIFs, if the object is
// unchanged in snapshot and its text is what was saved.
func (r *reusable) object(id types.ObjID, snapshot store.Snapshot) (text []byte, waifs []waifMark, ok bool) {
	for len(r.run.objects) > 0 && r.run.objects[0].id < id {
		r.run.objects = r.run.objects[1:]
	}
	if len(r.run.objects) == 0 || r.run.objects[0].id != id {
		return nil, nil, false
	}
	object := r.run.objects[0]
	if state, known := snapshot.ObjectState(id); !known || state != object.state {
		return nil, nil, false
	}
	text = r.text[object.at:object.end]
	if maphash.Bytes(r.seed, text) != object.sum {
		slog.Warn("the last checkpoint is damaged; writing the object afresh", slog.Int64("object", int64(id)))
		return nil, nil, false
	}
	for len(r.run.waifs) > 0 && r.run.waifs[0].at < object.at {
		r.run.waifs = r.run.waifs[1:]
	}
	for _, saved := range r.run.waifs {
		if saved.at >= object.end {
			break
		}
		waif, found := snapshot.Waif(saved.identity)
		if !found {
			return nil, nil, false
		}
		waifs = append(waifs, waifMark{at: saved.at - object.at, waif: waif, depth: saved.depth})
	}
	return text, waifs, true
}

// writeRunSlot adds slot id to the run being encoded, from old when that holds
// the slot's present text.
func (w *Writer) writeRunSlot(id types.ObjID, old *reusable) error {
	if old != nil {
		if text, waifs, ok := old.object(id, w.snapshot); ok {
			at := 0
			for _, mark := range waifs {
				if _, err := w.w.Write(text[at:mark.at]); err != nil {
					return err
				}
				w.run.leaveWaif(w.w, mark.waif, mark.depth)
				at = mark.at
			}
			w.reuse.reused.Add(1)
			_, err := w.w.Write(text[at:])
			return err
		}
	}
	return w.writeObjectSlot(id)
}

// note records the objects of an encoded run for the next checkpoint. An
// object that refers to an anonymous object is left out: the number it is
// saved under belongs to one checkpoint.
func (run *objectRun) note(object savedObject, anonymous bool) {
	if !anonymous && object.end > object.at {
		run.objects = append(run.objects, object)
	}
}

// sum fills in the checksums once the run's text is complete.
func (run *objectRun) sum(seed maphash.Seed) {
	text := run.text.Bytes()
	for i := range run.objects {
		object := &run.objects[i]
		object.sum = maphash.Bytes(seed, text[object.at:object.end])
	}
}

// remember records where a run written from start stands in the file.
func (t *textReuse) remember(run *objectRun, start, end int64, sizes []int64) {
	if len(run.objects) == 0 {
		return
	}
	saved := savedRun{start: start, end: end, objects: append([]savedObject(nil), run.objects...)}
	if len(run.waifs) > 0 {
		saved.waifs = make([]savedWaif, len(run.waifs))
		for i, mark := range run.waifs {
			saved.waifs[i] = savedWaif{at: mark.at, depth: mark.depth, size: sizes[i], identity: mark.waif.WaifIdentity()}
		}
	}
	t.next.runs[run.first] = saved
}

// position is the offset in the file of the next byte written.
func (w *Writer) position() int64 { return w.reuse.out.n + int64(w.w.Buffered()) }
