package format

import (
	"fmt"
	"log/slog"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/parser"
	"github.com/MongooseMoo/barn/types"
)

// LowerUnknownBuiltinCalls compiles the loaded verbs the way Toast's loader does
// (db_io.cc dbio_read_program, whose parser client has a warning callback): a
// call to a builtin the runtime lacks is rewritten to call_function("name",
// @args) and logged as a parser warning, instead of leaving a verb that cannot
// compile. set_verb_code still rejects such a call. c must be the compiler of
// the registry the runtime will use, and the call must precede
// NewStoreFromDatabase. A name that has become a keyword since the file's
// version is renamed first, in saved tasks too.
func (database *Database) LowerUnknownBuiltinCalls(c *compiler.Compiler) {
	type program struct {
		object   *store.ObjectBuilder
		index    int
		source   []string
		lowered  []string
		warnings []string
	}
	ids := make([]types.ObjID, 0, len(database.Objects))
	for id := range database.Objects {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var programs []*program
	addPrograms := func(builder *store.ObjectBuilder) {
		for index := 0; index < builder.VerbCount(); index++ {
			if source, ok := builder.VerbCodeByIndex(index); ok && len(source) > 0 {
				programs = append(programs, &program{object: builder, index: index, source: source})
			}
		}
	}
	for _, id := range ids {
		addPrograms(database.Objects[id])
	}
	for _, builder := range database.AnonymousObjs {
		addPrograms(builder)
	}

	// Every verb is parsed once; 24k Mongoose verbs take about 1.6 s on one core.
	work := make(chan *program, 256)
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range work {
				source, renamed := renameNewKeywords(p.source, database.Version)
				if renamed != "" {
					p.lowered, p.warnings = source, []string{renamed}
				}
				if lowered, warnings := c.LowerUnknownBuiltinCalls(source); lowered != nil {
					p.lowered = lowered
					for _, warning := range warnings {
						p.warnings = append(p.warnings, warning.Error())
					}
				}
			}
		}()
	}
	for _, p := range programs {
		work <- p
	}
	close(work)
	wg.Wait()

	for _, p := range programs {
		if p.lowered == nil {
			continue
		}
		builder := p.object
		builder.SetVerbCodeByIndex(p.index, p.lowered)
		// Toast names the program by definer and verb names (db_file.cc
		// fmt_verb_name) and logs each warning on its own line.
		name := types.NewObj(builder.ID()).String() + ":" + strings.Join(builder.VerbNamesAt(p.index), " ")
		LogParserWarnings(name, p.warnings)
	}
	for _, queued := range database.QueuedTasks {
		if source, renamed := renameNewKeywords(queued.Code, database.Version); renamed != "" {
			queued.Code = source
			LogParserWarnings("forked task", []string{renamed})
		}
	}
	for _, suspended := range database.SuspendedTasks {
		if suspended.Snapshot.VM == nil {
			continue
		}
		for index := range suspended.Snapshot.VM.Frames {
			frame := &suspended.Snapshot.VM.Frames[index]
			if frame.Native == nil {
				continue
			}
			if source, renamed := renameNewKeywords(frame.Program.Source, frame.Native.LanguageVersion); renamed != "" {
				frame.Program.Source = source
				LogParserWarnings("suspended task", []string{renamed})
			}
		}
	}
}

// renameNewKeywords returns source with its old uses of new keywords renamed
// and Toast's warning for the first, or source itself and "".
func renameNewKeywords(source []string, version int) ([]string, string) {
	text, name, at, changed := parser.RenameNewKeywords(strings.Join(source, "\n"), version)
	if !changed {
		return source, ""
	}
	return strings.Split(text, "\n"), fmt.Sprintf("Line %d:  Renaming old use of new keyword: %s", at.Line, name)
}

// LogParserWarnings logs a loaded program's warnings as Toast's loader does (db_io.cc my_warning).
func LogParserWarnings(program string, warnings []string) {
	slog.Info("PARSER: Warning in "+program+":", slog.String("src", "startup_parser"))
	for _, warning := range warnings {
		slog.Info("           "+warning, slog.String("src", "startup_parser"))
	}
}
