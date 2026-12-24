package format

import (
	"bufio"
	"bytes"
	"runtime"
	"sync"

	"github.com/MongooseMoo/barn/types"
)

// objectRunSlots is how many consecutive object slots one worker encodes at a
// time. One property value can be megabytes, so a run is kept short.
const objectRunSlots = 64

// objectRunWorkers is how many goroutines encode objects. A running server
// serves players while it writes a checkpoint, so at least half its
// processors stay free, and past four workers the Mongoose database gained
// little.
func objectRunWorkers() int {
	return min(4, max(1, runtime.GOMAXPROCS(0)/2))
}

// objectRun is the encoded text of consecutive object slots, complete except
// for its WAIFs. A WAIF's text depends on whether an earlier one in the file
// already defined it, which only the goroutine that writes the runs in order
// knows.
type objectRun struct {
	first types.ObjID
	text  bytes.Buffer
	waifs []waifMark
	// objects describes the live objects in text for the next checkpoint, and
	// anonymous is set when the text names an anonymous object.
	objects   []savedObject
	anonymous bool
	old       []byte // storage for text read from the last checkpoint
	err       error
	ready     chan struct{} // receives once per encoding
}

// waifMark is a WAIF left out of a run's text at offset at.
type waifMark struct {
	at    int
	waif  types.Value
	depth int
}

// writeObjectSlots writes slots #0 through last in order. Workers encode them
// in runs; this goroutine puts the runs in the file with their WAIFs. A single
// worker would only add copying, so this goroutine then writes each object,
// unless text can be reused.
func (w *Writer) writeObjectSlots(last types.ObjID, workers int) error {
	if workers < 2 && w.reuse == nil {
		for id := types.ObjID(0); id <= last; id++ {
			if err := w.writeObjectSlot(id); err != nil {
				return err
			}
		}
		return nil
	}

	// Every run is in free, or on its way through work and ordered, so a send
	// on those channels never blocks.
	free := make(chan *objectRun, 2*workers)
	work := make(chan *objectRun, cap(free))
	ordered := make(chan *objectRun, cap(free))
	stop := make(chan struct{})
	for range cap(free) {
		free <- &objectRun{ready: make(chan struct{}, 1)}
	}

	// The caller may change or drop the snapshot after a failed write.
	var encoding sync.WaitGroup
	defer encoding.Wait()
	defer close(stop)

	encoding.Go(func() {
		defer close(ordered)
		defer close(work)
		for first := types.ObjID(0); first <= last; first += objectRunSlots {
			select {
			case run := <-free:
				run.first = first
				ordered <- run
				work <- run
			case <-stop:
				return
			}
		}
	})
	for range workers {
		encoding.Go(func() {
			encoder := NewWriter(nil, w.snapshot)
			encoder.reuse = w.reuse
			for run := range work {
				encoder.encodeRun(run, last)
				run.ready <- struct{}{}
			}
		})
	}

	for run := range ordered {
		<-run.ready
		if run.err != nil {
			return run.err
		}
		if err := w.writeRun(run); err != nil {
			return err
		}
		free <- run
	}
	return nil
}

// encodeRun fills run with its slots' text, reusing its storage.
func (w *Writer) encodeRun(run *objectRun, last types.ObjID) {
	run.text.Reset()
	clear(run.waifs)
	run.waifs = run.waifs[:0]
	w.w.Reset(&run.text)
	w.run = run
	run.err = nil
	run.objects = run.objects[:0]
	var old *reusable
	if w.reuse != nil {
		if old = w.reuse.load(run.first, w.snapshot, run.old); old != nil {
			run.old = old.text
		}
	}
	for id := run.first; id <= min(last, run.first+objectRunSlots-1); id++ {
		at := run.length(w.w)
		run.anonymous = false
		if run.err = w.writeRunSlot(id, old); run.err != nil {
			return
		}
		if w.reuse != nil {
			if state, known := w.snapshot.ObjectState(id); known {
				run.note(savedObject{id: id, state: state, at: at, end: run.length(w.w)}, run.anonymous)
			}
		}
	}
	if run.err = w.w.Flush(); run.err == nil && w.reuse != nil {
		run.sum(w.reuse.next.seed)
	}
}

// length is how much text the run has, counting what is still in buffered.
func (run *objectRun) length(buffered *bufio.Writer) int { return run.text.Len() + buffered.Buffered() }

// leaveWaif records that waif belongs at the current end of the run's text.
func (run *objectRun) leaveWaif(buffered *bufio.Writer, waif types.Value, depth int) {
	run.waifs = append(run.waifs, waifMark{at: run.length(buffered), waif: waif, depth: depth})
}

// writeRun writes an encoded run and the WAIFs it left out.
func (w *Writer) writeRun(run *objectRun) error {
	text, at := run.text.Bytes(), 0
	var start int64
	var sizes []int64
	if w.reuse != nil {
		start = w.position()
	}
	for _, mark := range run.waifs {
		if _, err := w.w.Write(text[at:mark.at]); err != nil {
			return err
		}
		var before int64
		if w.reuse != nil {
			before = w.position()
		}
		if err := w.writeWaif(mark.waif, mark.depth); err != nil {
			return err
		}
		if w.reuse != nil {
			sizes = append(sizes, w.position()-before)
		}
		at = mark.at
	}
	if _, err := w.w.Write(text[at:]); err != nil {
		return err
	}
	if w.reuse != nil {
		w.reuse.remember(run, start, w.position(), sizes)
	}
	return nil
}
