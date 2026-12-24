package format

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strconv"
	"sync"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// readRunBytes is how much text a run of objects holds before it is closed,
// and how much is read from the file at a time. A run always ends with a whole
// object.
const readRunBytes = 256 * 1024

// readRunWorkers is how many goroutines parse objects while a database loads.
// One goroutine finds where the objects end, and more than eight workers wait
// for it.
func readRunWorkers() int {
	return min(8, runtime.GOMAXPROCS(0))
}

// readRun is the text of consecutive object slots and, once parsed, what it
// holds.
type readRun struct {
	first, count int
	text         []byte
	// waifs holds the file's WAIFs up to the end of this run, by index, and
	// waifBase is how many of them come before it. References may name a WAIF
	// another run defines, so the scanner makes every WAIF.
	waifs    []types.Value
	waifBase int
	// unscanned marks a run cut short at text the scanner could not follow.
	unscanned bool

	objects []*store.ObjectBuilder
	parsed  *Database
	err     error
	ready   chan struct{} // receives once per parse
}

// readObjectSlots reads the numbered objects section and returns the reader to
// continue from. A scanner cuts the section into runs, workers parse them with
// readObjectCommon, and this goroutine collects them in file order. The scanner
// checks nothing: from the first text it cannot follow, the objects are read
// one at a time, which reports what is wrong with them.
func (database *Database) readObjectSlots(r *bufio.Reader, count, workers int) (*bufio.Reader, error) {
	if workers < 2 {
		return r, database.readObjectSlotsInOrder(r, 0, count)
	}
	// Every run is in free, or on its way through work and ordered, so a send
	// on those channels never blocks.
	free := make(chan *readRun, 2*workers)
	work := make(chan *readRun, cap(free))
	ordered := make(chan *readRun, cap(free))
	stop := make(chan struct{})
	for range cap(free) {
		free <- &readRun{ready: make(chan struct{}, 1)}
	}

	var reading sync.WaitGroup
	defer reading.Wait()
	defer close(stop)

	scanner := newObjectScanner(r, database)
	reading.Go(func() {
		defer close(ordered)
		defer close(work)
		for first := 0; first < count; {
			var run *readRun
			select {
			case run = <-free:
			case <-stop:
				return
			}
			scanner.scan(run, first, count)
			first += run.count
			ordered <- run
			if run.unscanned {
				return
			}
			work <- run
		}
	})
	for range workers {
		reading.Go(func() {
			for run := range work {
				run.parse(database)
				run.ready <- struct{}{}
			}
		})
	}

	for run := range ordered {
		if run.unscanned {
			rest := continueReader(run.text, r)
			return rest, database.readObjectSlotsInOrder(rest, run.first, count)
		}
		<-run.ready
		if run.err != nil {
			return nil, run.err
		}
		database.collect(run)
		free <- run
	}
	return continueReader(scanner.ahead, r), nil
}

// continueReader reads text, which was read ahead of r, and then r.
func continueReader(text []byte, r *bufio.Reader) *bufio.Reader {
	return bufio.NewReaderSize(io.MultiReader(bytes.NewReader(text), r), checkpointBufferSize)
}

// readObjectSlotsInOrder reads slots first to count-1 one at a time.
func (database *Database) readObjectSlotsInOrder(r *bufio.Reader, first, count int) error {
	for slot := first; slot < count; slot++ {
		obj, err := database.readObjectCommon(r, true, types.ObjID(slot))
		if err != nil {
			return fmt.Errorf("read object %d: %w", slot, err)
		}
		if obj != nil {
			database.Objects[obj.ID()] = obj
		}
	}
	return nil
}

// parse reads the run's objects into a Database of their own that shares the
// loading one's strings.
func (run *readRun) parse(loading *Database) {
	run.parsed = &Database{
		Version:       loading.Version,
		loadedStrings: loading.loadedStrings,
		scannedWaifs:  run.waifs,
		waifBase:      run.waifBase,
	}
	run.objects, run.err = run.objects[:0], nil
	r := bufio.NewReaderSize(bytes.NewReader(run.text), 64*1024)
	for slot := run.first; slot < run.first+run.count; slot++ {
		obj, err := run.parsed.readObjectCommon(r, true, types.ObjID(slot))
		if err != nil {
			run.err = fmt.Errorf("read object %d: %w", slot, err)
			return
		}
		if obj != nil {
			run.objects = append(run.objects, obj)
		}
	}
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		run.err = fmt.Errorf("objects %d to %d end before their text does", run.first, run.first+run.count-1)
	}
}

// collect adds a parsed run to the database. Runs are collected in file order.
func (database *Database) collect(run *readRun) {
	for _, obj := range run.objects {
		database.Objects[obj.ID()] = obj
	}
	clear(run.objects)
	database.RecycledObjs = append(database.RecycledObjs, run.parsed.RecycledObjs...)
	database.startupRepairLogs = append(database.startupRepairLogs, run.parsed.startupRepairLogs...)
	database.savedWaifs = append(database.savedWaifs, run.parsed.savedWaifs...)
	database.loadedWaifCount += run.parsed.loadedWaifCount
	run.parsed = nil
}

// errUnscanned stops a scan at text the scanner cannot follow.
var errUnscanned = errors.New("unscanned text")

// objectScanner cuts the file into runs. It follows only what it needs to find
// where an object ends, and makes the WAIFs.
type objectScanner struct {
	r *bufio.Reader
	// text is the current run's text and what was read past it. Bytes before
	// at are scanned. ahead is what was read past the last run.
	text, ahead []byte
	at          int
	identities  []types.WaifIdentity
	waifs       []types.Value
}

func newObjectScanner(r *bufio.Reader, database *Database) *objectScanner {
	scanner := &objectScanner{r: r, identities: database.waifIdentities}
	for _, saved := range database.savedWaifs {
		scanner.waifs = append(scanner.waifs, saved.waif)
	}
	return scanner
}

// scan fills run with the objects from slot first on. An unscanned run holds
// everything read so far.
func (s *objectScanner) scan(run *readRun, first, count int) {
	run.first, run.count = first, 0
	run.waifBase = len(s.waifs)
	s.text, s.at = append(run.text[:0], s.ahead...), 0
	for first+run.count < count && s.at < readRunBytes {
		if s.object() != nil {
			run.text, run.unscanned = s.text, true
			return
		}
		run.count++
	}
	s.ahead = append(s.ahead[:0], s.text[s.at:]...)
	run.text = s.text[:s.at]
	run.waifs = s.waifs
}

// line returns the next line without its newline. The bytes are valid only
// until the next one.
func (s *objectScanner) line() ([]byte, error) {
	searched := s.at
	for {
		if n := bytes.IndexByte(s.text[searched:], '\n'); n >= 0 {
			line := s.text[s.at : searched+n]
			s.at = searched + n + 1
			return line, nil
		}
		searched = len(s.text)
		s.text = slices.Grow(s.text, readRunBytes)
		n, err := s.r.Read(s.text[searched : searched+readRunBytes])
		s.text = s.text[:searched+n]
		if n == 0 && err != nil {
			return nil, err
		}
	}
}

func (s *objectScanner) lines(n int) error {
	for range n {
		if _, err := s.line(); err != nil {
			return err
		}
	}
	return nil
}

func (s *objectScanner) number() (int, error) {
	line, err := s.line()
	if err != nil {
		return 0, err
	}
	// Most lines are short plain numbers.
	if len(line) > 0 && len(line) <= 9 {
		n := 0
		for _, c := range line {
			if c < '0' || c > '9' {
				return strconv.Atoi(string(bytes.TrimSpace(line)))
			}
			n = n*10 + int(c-'0')
		}
		return n, nil
	}
	return strconv.Atoi(string(bytes.TrimSpace(line)))
}

// count reads a number of things that follow.
func (s *objectScanner) count() (int, error) {
	n, err := s.number()
	if err == nil && n < 0 {
		return 0, errUnscanned
	}
	return n, err
}

func (s *objectScanner) object() error {
	label, err := s.line()
	if err != nil {
		return err
	}
	if bytes.HasSuffix(bytes.TrimSpace(label), []byte(" recycled")) {
		return nil
	}
	if err := s.lines(3); err != nil { // name, flags, owner
		return err
	}
	for range 5 { // location, last move, contents, parents, children
		if err := s.value(0); err != nil {
			return err
		}
	}
	verbs, err := s.count()
	if err != nil {
		return err
	}
	for range verbs { // name, owner, perms, prep
		if err := s.lines(4); err != nil {
			return err
		}
	}
	definitions, err := s.count()
	if err != nil {
		return err
	}
	if err := s.lines(definitions); err != nil {
		return err
	}
	slots, err := s.count()
	if err != nil {
		return err
	}
	for range slots {
		if err := s.value(0); err != nil {
			return err
		}
		if err := s.lines(2); err != nil { // owner, perms
			return err
		}
	}
	return nil
}

func (s *objectScanner) values(n, depth int) error {
	for range n {
		if err := s.value(depth); err != nil {
			return err
		}
	}
	return nil
}

func (s *objectScanner) value(depth int) error {
	if depth > maxCheckpointNesting {
		return errUnscanned
	}
	code, err := s.number()
	if err != nil {
		return err
	}
	switch code {
	case TypeInt, TypeObj, TypeStr, TypeErr, TypeCatch, TypeFinally, TypeFloat, TypeAnon, TypeBool:
		_, err := s.line()
		return err
	case TypeClear, TypeNone:
		return nil
	case TypeList:
		n, err := s.count()
		if err != nil {
			return err
		}
		return s.values(n, depth+1)
	case TypeMap:
		n, err := s.count()
		if err != nil {
			return err
		}
		for range n {
			if err := s.values(2, depth+1); err != nil {
				return err
			}
		}
		return nil
	case TypeWaif:
		return s.waif(depth)
	}
	return errUnscanned
}

func (s *objectScanner) waif(depth int) error {
	marker, err := s.line()
	if err != nil {
		return err
	}
	if marker = bytes.TrimSpace(marker); len(marker) == 0 {
		return errUnscanned
	}
	if marker[0] == 'r' {
		return s.lines(1) // terminator
	}
	if marker[0] != 'c' {
		return errUnscanned
	}
	class, err := s.objID()
	if err != nil {
		return err
	}
	owner, err := s.objID()
	if err != nil {
		return err
	}
	s.waifs = append(s.waifs, newLoadedWaif(class, owner, s.identities, len(s.waifs)))
	if err := s.lines(1); err != nil { // property definition count
		return err
	}
	for {
		index, err := s.number()
		if err != nil {
			return err
		}
		if index < 0 {
			return s.lines(1) // terminator
		}
		if err := s.value(depth + 1); err != nil {
			return err
		}
	}
}

func (s *objectScanner) objID() (types.ObjID, error) {
	line, err := s.line()
	if err != nil {
		return 0, err
	}
	return parseObjID(line)
}
