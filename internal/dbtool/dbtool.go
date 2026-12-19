package dbtool

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// parseObjID parses "#N" or "N" to types.ObjID
func parseObjID(s string) (types.ObjID, error) {
	s = strings.TrimPrefix(s, "#")
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid object ID: %s", s)
	}
	return types.ObjID(id), nil
}

// parseObjVerb parses "#N:verbname" to (objID, verbName)
func parseObjVerb(s string) (types.ObjID, string, error) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, "", fmt.Errorf("invalid format, expected #obj:verb (e.g., #0:do_login_command)")
	}
	objID, err := parseObjID(parts[0])
	if err != nil {
		return 0, "", err
	}
	return objID, parts[1], nil
}

// DumpVerbCode dumps verb source code
func DumpVerbCode(out, errOut io.Writer, store *dbstore.Store, spec string) error {
	objID, verbName, err := parseObjVerb(spec)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}

	verb, defObjID, err := store.DirectTxn().FindVerb(objID, verbName)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}

	fmt.Fprintf(out, "=== #%d:%s ===\n", defObjID, verbName)
	fmt.Fprintf(out, "Names: %s\n", strings.Join(verb.Names, " "))
	fmt.Fprintf(out, "Owner: #%d\n", verb.Owner)
	fmt.Fprintf(out, "Perms: %s\n", verb.Perms.String())
	fmt.Fprintf(out, "--- Code (%d lines) ---\n", len(verb.Code))
	for i, line := range verb.Code {
		fmt.Fprintf(out, "%4d: %s\n", i+1, line)
	}
	return nil
}

// DumpListVerbs lists all verbs on an object
func DumpListVerbs(out, errOut io.Writer, store *dbstore.Store, spec string) error {
	objID, err := parseObjID(spec)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}

	obj, ok := store.Get(objID)
	if !ok {
		fmt.Fprintf(errOut, "Error: object #%d not found\n", objID)
		return errors.New("inspection failed")
	}

	fmt.Fprintf(out, "=== Verbs on #%d (%s) ===\n", objID, obj.Name)
	fmt.Fprintf(out, "Count: %d\n\n", obj.VerbCount)

	for i := 0; i < obj.VerbCount; i++ {
		view, errCode := store.DirectTxn().VerbByIndex(objID, i)
		if errCode != types.E_NONE {
			continue
		}
		fmt.Fprintf(out, "%3d. %-30s owner=#%-6d perms=%-4s lines=%d\n",
			i, strings.Join(view.Names, " "), view.Owner, view.Perms.String(), len(view.Code))
	}
	return nil
}

// GrepVerbs prints every verb source line in the database that matches the
// regular expression pattern, as "#obj:verb:line: text", objects in id order
// and verbs in their order on the object. The verb is named by its first name.
func GrepVerbs(out, errOut io.Writer, store *dbstore.Store, pattern string) error {
	re, err := regexp.Compile(pattern)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}
	txn := store.DirectTxn()
	for id := types.ObjID(0); id <= txn.MaxObject(); id++ {
		obj, ok := store.Get(id)
		if !ok {
			continue
		}
		for i := 0; i < obj.VerbCount; i++ {
			view, errCode := txn.VerbByIndex(id, i)
			if errCode != types.E_NONE || len(view.Names) == 0 {
				continue
			}
			for n, line := range view.Code {
				if re.MatchString(line) {
					fmt.Fprintf(out, "#%d:%s:%d: %s\n", id, view.Names[0], n+1, line)
				}
			}
		}
	}
	return nil
}

// DumpObjInfo shows detailed object info
func DumpObjInfo(out, errOut io.Writer, store *dbstore.Store, spec string) error {
	objID, err := parseObjID(spec)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}

	obj, ok := store.Get(objID)
	if !ok {
		fmt.Fprintf(errOut, "Error: object #%d not found\n", objID)
		return errors.New("inspection failed")
	}

	fmt.Fprintf(out, "=== Object #%d ===\n", objID)
	fmt.Fprintf(out, "Name:     %s\n", obj.Name)
	fmt.Fprintf(out, "Owner:    #%d\n", obj.Owner)
	fmt.Fprintf(out, "Location: #%d\n", obj.Location)
	fmt.Fprintf(out, "Flags:    0x%x", obj.Flags)

	// Decode flags
	var flagNames []string
	if obj.Flags.Has(dbstore.FlagUser) {
		flagNames = append(flagNames, "player")
	}
	if obj.Flags.Has(dbstore.FlagProgrammer) {
		flagNames = append(flagNames, "programmer")
	}
	if obj.Flags.Has(dbstore.FlagWizard) {
		flagNames = append(flagNames, "wizard")
	}
	if obj.Flags.Has(dbstore.FlagRead) {
		flagNames = append(flagNames, "r")
	}
	if obj.Flags.Has(dbstore.FlagWrite) {
		flagNames = append(flagNames, "w")
	}
	if obj.Flags.Has(dbstore.FlagFertile) {
		flagNames = append(flagNames, "f")
	}
	if len(flagNames) > 0 {
		fmt.Fprintf(out, " (%s)", strings.Join(flagNames, ", "))
	}
	fmt.Fprintln(out)

	// Parents
	parents, _ := store.DirectTxn().Parents(objID)
	fmt.Fprintf(out, "Parents:  ")
	if len(parents) == 0 {
		fmt.Fprintln(out, "(none)")
	} else {
		for i, p := range parents {
			if i > 0 {
				fmt.Fprint(out, ", ")
			}
			fmt.Fprintf(out, "#%d", p)
		}
		fmt.Fprintln(out)
	}

	// Children
	children, _ := store.DirectTxn().Children(objID)
	fmt.Fprintf(out, "Children: ")
	if len(children) == 0 {
		fmt.Fprintln(out, "(none)")
	} else {
		for i, c := range children {
			if i > 0 {
				fmt.Fprint(out, ", ")
			}
			fmt.Fprintf(out, "#%d", c)
		}
		fmt.Fprintln(out)
	}

	// Properties
	propNames, _ := store.DirectTxn().DefinedPropertyNames(objID)
	fmt.Fprintf(out, "\n--- Properties (%d) ---\n", len(propNames))
	sort.Strings(propNames)
	for _, name := range propNames {
		prop, ok, _ := store.DirectTxn().LocalProperty(objID, name)
		if !ok {
			continue
		}
		const previewBytes = 60
		valStr := prop.Value.StringPrefix(previewBytes + 1)
		if len(valStr) > previewBytes {
			end := 0
			for i := range valStr {
				if i > previewBytes-len("...") {
					break
				}
				end = i
			}
			valStr = valStr[:end] + "..."
		}
		fmt.Fprintf(out, "  %-25s = %-60s  owner=#%-6d perms=%s\n",
			name, valStr, prop.Owner, prop.Perms.String())
	}

	// Verbs
	fmt.Fprintf(out, "\n--- Verbs (%d) ---\n", obj.VerbCount)
	for i := 0; i < obj.VerbCount; i++ {
		view, errCode := store.DirectTxn().VerbByIndex(objID, i)
		if errCode != types.E_NONE {
			continue
		}
		fmt.Fprintf(out, "  %3d. %-30s owner=#%-6d perms=%-4s lines=%d\n",
			i, strings.Join(view.Names, " "), view.Owner, view.Perms.String(), len(view.Code))
	}
	return nil
}

// EvalSession evaluates MOO source over a loaded database the way Toast's
// emergency mode does: as the database's first wizard, through the same engine
// runtime and eval path a live ";" command uses, rooted in Toast's
// "emergency_mode" activation instead of a ";" command's frames. That is what makes
// protected-builtin redirection (#0:bf_<name>), callers(), task_id(), fork and
// suspend behave in the tool exactly as they do on the server.
type EvalSession struct {
	runtime *engine.Runtime
	store   *dbstore.Store
	wizard  types.ObjID
}

// NewEvalSession starts a runtime over store. Evaluation mutates the store in
// memory only; Close stops the runtime and releases builtin-session resources.
func NewEvalSession(store *dbstore.Store, options config.Options) (*EvalSession, error) {
	wizard, ok := firstWizard(store)
	if !ok {
		return nil, errors.New("database has no wizard to evaluate as")
	}
	runtime := engine.NewRuntimeWithOptions(store, options)
	if err := runtime.Session().ConfigureWASM(options.WASMDirectory); err != nil {
		runtime.Stop()
		_ = runtime.Session().Close()
		return nil, fmt.Errorf("configure WASM builtins: %w", err)
	}
	runtime.Session().LoadServerOptionsFromStore(store)
	runtime.SetEmergencyMode(true)
	return &EvalSession{runtime: runtime, store: store, wizard: wizard}, nil
}

func (s *EvalSession) Close() error {
	s.runtime.Stop()
	return s.runtime.Session().Close()
}

// LoadStore reads the database at path without changing any file and builds
// its store as the server does, compiling calls to builtins missing from the
// registry an EvalSession with these options runs on as call_function calls.
func LoadStore(path string, options config.Options) (*dbstore.Store, error) {
	database, err := dbformat.LoadDatabaseReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("load database: %w", err)
	}
	registry, err := builtins.NewRegistryFromDescriptors(options.Capabilities(), vm.Descriptors())
	if err != nil {
		return nil, fmt.Errorf("construct builtin registry: %w", err)
	}
	database.LowerUnknownBuiltinCalls(registry.Compiler())
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		return nil, fmt.Errorf("construct store from database: %w", err)
	}
	return store, nil
}

// firstWizard mirrors Toast's emergency mode (server.cc emergency_mode): the
// lowest-numbered object carrying the wizard flag.
func firstWizard(store *dbstore.Store) (types.ObjID, bool) {
	txn := store.DirectTxn()
	last := txn.MaxObject()
	for id := types.ObjID(0); id <= last; id++ {
		if isWizard, errCode := txn.HasObjectFlag(id, dbstore.FlagWizard); errCode == types.E_NONE && isWizard {
			return id, true
		}
	}
	return types.ObjNothing, false
}

// recheckWizard repeats the check Toast's emergency mode makes before every
// command (server.cc emergency_mode): when an earlier input left the session's
// wizard without the wizard flag (cleared it, recycled the object, or
// renumbered it away), later inputs run as the lowest-numbered wizard instead,
// announced with Toast's own two lines. With no wizard left the session keeps
// its object, so the input fails the way it would have before.
func (s *EvalSession) recheckWizard(diagOut io.Writer) {
	txn := s.store.DirectTxn()
	if isWizard, errCode := txn.HasObjectFlag(s.wizard, dbstore.FlagWizard); errCode == types.E_NONE && isWizard {
		return
	}
	wizard, ok := firstWizard(s.store)
	if !ok {
		return
	}
	fmt.Fprintf(diagOut, "** Object #%d is not a wizard...\n", s.wizard)
	fmt.Fprintf(diagOut, "** Now running emergency commands as #%d ...\n\n", wizard)
	s.wizard = wizard
}

// eval runs one input: the lines of one program. The input is compiled as a
// statement list first, so "x = 1; return x + 1;" runs every statement; input
// that is not a statement list is evaluated as an expression, the way Toast's
// ";expr" wraps it in "return expr;". When neither form compiles the returned
// error carries the diagnostic for the form the input most resembles.
func (s *EvalSession) eval(source []string) (engine.EvalOutcome, error) {
	outcome := s.runtime.Eval(s.wizard, source)
	if len(outcome.Diagnostics) == 0 {
		return outcome, nil
	}
	statementDiag := outcome.Diagnostics[0]
	outcome = s.runtime.Eval(s.wizard, asExpression(source))
	if len(outcome.Diagnostics) == 0 {
		return outcome, nil
	}
	diag := outcome.Diagnostics[0]
	if slices.ContainsFunc(source, func(line string) bool { return strings.Contains(line, ";") }) {
		diag = statementDiag
	}
	return outcome, errors.New(diag.Error())
}

// asExpression wraps source in "return ...;" without moving any of it to
// another line, so line numbers still point into the input.
func asExpression(source []string) []string {
	if len(source) == 0 {
		return source
	}
	wrapped := slices.Clone(source)
	wrapped[0] = "return " + wrapped[0]
	wrapped[len(wrapped)-1] += ";"
	return wrapped
}

// completed reports whether an evaluation ran to its end, rather than stopping
// on an uncaught error or an internal panic.
func completed(outcome engine.EvalOutcome) bool {
	flow := outcome.Result.Flow
	return outcome.Panic == nil && (flow == types.FlowReturn || flow == types.FlowNormal)
}

// resultLine renders an evaluation the way the tool prints it: "=> VALUE" for
// a completed program (one that returns nothing prints 0, as Toast's emergency
// mode does), "=> *Aborted*" for an unreported abort, and "Error: CODE"
// for an uncaught error.
func resultLine(outcome engine.EvalOutcome) string {
	if outcome.Panic != nil {
		return fmt.Sprintf("Error: internal error: %v", outcome.Panic)
	}
	result := outcome.Result
	if completed(outcome) {
		if result.Val.IsNone() {
			return "=> 0"
		}
		return "=> " + builtins.PublicLiteral(result.Val)
	}
	if result.Unreported {
		return "=> *Aborted*"
	}
	return "Error: " + result.Error.String()
}

// Print evaluates one input and writes its result line to out. Input that does
// not compile has no result line; its "Compile error: ..." goes to diagOut
// instead. Print reports whether the input compiled and, if it did, whether
// the program completed.
func (s *EvalSession) Print(out, diagOut io.Writer, source []string) (compiled, ran bool) {
	s.recheckWizard(diagOut)
	outcome, err := s.eval(source)
	if err != nil {
		fmt.Fprintf(diagOut, "Compile error: %v\n", err)
		return false, false
	}
	fmt.Fprintln(out, resultLine(outcome))
	return true, completed(outcome)
}

// EvalExpression evaluates one MOO input (a statement list, or an expression)
// as the database's first wizard and prints its result line.
func EvalExpression(out, errOut io.Writer, store *dbstore.Store, expr string, options config.Options) (err error) {
	session, err := NewEvalSession(store, options)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			fmt.Fprintf(errOut, "Error: %v\n", closeErr)
			err = errors.Join(err, closeErr)
		}
	}()
	if compiled, _ := session.Print(out, errOut, []string{expr}); !compiled {
		return errors.New("inspection failed")
	}
	return nil
}

// EvalFile evaluates one MOO input per line of the named file, printing one
// result line ("=> VALUE", "Error: CODE" or "Compile error: ...") per input
// line, in order. Blank lines and lines starting with "##" are echoed as
// "-- skipped" so line counts stay aligned with the input for differential
// drivers. One session serves the whole file, so load_server_options() on an
// early line governs later lines, as in a Toast emergency-mode session.
func EvalFile(out, errOut io.Writer, store *dbstore.Store, path string, options config.Options) (err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}
	session, err := NewEvalSession(store, options)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			fmt.Fprintf(errOut, "Error: %v\n", closeErr)
			err = errors.Join(err, closeErr)
		}
	}()
	for _, line := range SourceLines(data) {
		input := strings.TrimSpace(line)
		if input == "" || strings.HasPrefix(input, "##") {
			fmt.Fprintln(out, "-- skipped")
			continue
		}
		session.Print(out, out, []string{input})
	}
	return nil
}

// SourceLines splits the contents of a MOO source file into its lines,
// whichever line ending it was saved with.
func SourceLines(data []byte) []string {
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}

// DumpObjRawCommand dumps raw database fields for debugging
func DumpObjRawCommand(out, errOut io.Writer, store *dbstore.Store, spec string) error {
	objID, err := parseObjID(spec)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}

	obj, ok := store.Get(objID)
	if !ok {
		fmt.Fprintf(errOut, "Error: object #%d not found\n", objID)
		return errors.New("inspection failed")
	}

	parents, _ := store.DirectTxn().Parents(objID)
	children, _ := store.DirectTxn().Children(objID)
	contents, _ := store.DirectTxn().Contents(objID)

	fmt.Fprintf(out, "=== Raw Object Data #%d ===\n", objID)
	fmt.Fprintf(out, "ID:         %d\n", obj.ID)
	fmt.Fprintf(out, "Name:       %q\n", obj.Name)
	fmt.Fprintf(out, "Owner:      #%d\n", obj.Owner)
	fmt.Fprintf(out, "Location:   #%d\n", obj.Location)
	fmt.Fprintf(out, "Flags:      0x%x (%d)\n", obj.Flags, obj.Flags)
	fmt.Fprintf(out, "Anonymous:  %v\n", obj.Anonymous)

	fmt.Fprintf(out, "\nParents:    [")
	for i, p := range parents {
		if i > 0 {
			fmt.Fprint(out, ", ")
		}
		fmt.Fprintf(out, "#%d", p)
	}
	fmt.Fprintf(out, "] (count=%d)\n", len(parents))

	fmt.Fprintf(out, "Children:   [")
	for i, c := range children {
		if i > 0 {
			fmt.Fprint(out, ", ")
		}
		fmt.Fprintf(out, "#%d", c)
	}
	fmt.Fprintf(out, "] (count=%d)\n", len(children))

	fmt.Fprintf(out, "Contents:   [")
	for i, c := range contents {
		if i > 0 {
			fmt.Fprint(out, ", ")
		}
		fmt.Fprintf(out, "#%d", c)
	}
	fmt.Fprintf(out, "] (count=%d)\n", len(contents))

	fmt.Fprintf(out, "\nVerbList:   %d verbs\n", obj.VerbCount)
	for i := 0; i < obj.VerbCount; i++ {
		view, errCode := store.DirectTxn().VerbByIndex(objID, i)
		if errCode != types.E_NONE {
			continue
		}
		fmt.Fprintf(out, "  [%d] %q (names=%d, owner=#%d, code=%d lines)\n",
			i, strings.Join(view.Names, " "), len(view.Names), view.Owner, len(view.Code))
	}

	verbNames, _ := store.DirectTxn().VerbNames(objID)
	fmt.Fprintf(out, "\nVerbs map:  %d entries\n", len(verbNames))

	propNames, _ := store.DirectTxn().DefinedPropertyNames(objID)
	fmt.Fprintf(out, "\nProperties: %d entries\n", len(propNames))
	for _, name := range propNames {
		prop, ok, _ := store.DirectTxn().LocalProperty(objID, name)
		if !ok {
			continue
		}
		fmt.Fprintf(out, "  %q: owner=#%d perms=%s type=%T\n",
			name, prop.Owner, prop.Perms.String(), prop.Value)
	}
	return nil
}

// VerbLookupCommand shows where a verb would be found (which parent)
func VerbLookupCommand(out, errOut io.Writer, store *dbstore.Store, spec string) error {
	objID, verbName, err := parseObjVerb(spec)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}

	fmt.Fprintf(out, "=== Verb Lookup: #%d:%s ===\n\n", objID, verbName)

	// Check if object exists
	obj, ok := store.Get(objID)
	if !ok {
		fmt.Fprintf(errOut, "Error: object #%d not found\n", objID)
		return errors.New("inspection failed")
	}

	fmt.Fprintf(out, "Starting object: #%d (%s)\n", objID, obj.Name)

	// Try to find the verb
	tx := store.DirectTxn()
	verb, defObjID, err := tx.FindVerb(objID, verbName)
	if err != nil {
		fmt.Fprintf(out, "\nResult: NOT FOUND\n")
		fmt.Fprintf(out, "Error: %v\n", err)

		// Show the search path
		fmt.Fprintf(out, "\nSearch path:\n")
		for _, visit := range verbLookupWalk(tx, objID, types.ObjNothing) {
			indent := strings.Repeat("  ", visit.depth)
			currentObj, ok := store.Get(visit.id)
			if !ok {
				fmt.Fprintf(out, "%s#%d (NOT FOUND)\n", indent, visit.id)
				continue
			}
			fmt.Fprintf(out, "%s#%d (%s) - %d verbs\n", indent, visit.id, currentObj.Name, currentObj.VerbCount)
		}
		return errors.New("inspection failed")
	}

	fmt.Fprintf(out, "\nResult: FOUND on #%d\n", defObjID)

	if defObjID == objID {
		fmt.Fprintf(out, "  (defined directly on this object)\n")
	} else {
		fmt.Fprintf(out, "  (inherited from parent)\n")

		// Show the inheritance chain to the definition
		fmt.Fprintf(out, "\nInheritance chain:\n")
		visits := verbLookupWalk(tx, objID, defObjID)
		last := len(visits) - 1
		if visits[last].id != defObjID {
			fmt.Fprintf(out, "  [no inheritance path to #%d]\n", defObjID)
		} else {
			var chain []types.ObjID
			for index := last; index >= 0; index = visits[index].from {
				chain = append(chain, visits[index].id)
			}
			slices.Reverse(chain)
			for depth, id := range chain {
				currentObj, _ := store.Get(id)
				marker := ""
				if id == defObjID {
					marker = " *** VERB DEFINED HERE ***"
				}
				fmt.Fprintf(out, "%s#%d (%s)%s\n", strings.Repeat("  ", depth), id, currentObj.Name, marker)
			}
		}
	}

	fmt.Fprintf(out, "\nVerb details:\n")
	fmt.Fprintf(out, "  Names:   %s\n", strings.Join(verb.Names, " "))
	fmt.Fprintf(out, "  Owner:   #%d\n", verb.Owner)
	fmt.Fprintf(out, "  Perms:   %s\n", verb.Perms.String())
	fmt.Fprintf(out, "  ArgSpec: %s %s %s\n", verb.ArgSpec.This, verb.ArgSpec.Prep, verb.ArgSpec.That)
	fmt.Fprintf(out, "  Code:    %d lines\n", len(verb.Code))
	return nil
}

type verbLookupVisit struct {
	id    types.ObjID
	from  int // Index of the preceding object in the path, or -1 for the receiver.
	depth int
}

// verbLookupWalk displays the depth-first order used by StoreTxn.FindVerb.
// Visiting a node when it comes off the stack preserves the first route to it.
func verbLookupWalk(tx *dbstore.StoreTxn, start, definer types.ObjID) []verbLookupVisit {
	stack := []verbLookupVisit{{id: start, from: -1}}
	seen := make(map[types.ObjID]bool)
	var visits []verbLookupVisit
	for len(stack) > 0 {
		last := len(stack) - 1
		visit := stack[last]
		stack = stack[:last]
		if seen[visit.id] {
			continue
		}
		seen[visit.id] = true
		from := len(visits)
		visits = append(visits, visit)
		if definer != types.ObjNothing && visit.id == definer {
			break
		}
		parents, _ := tx.Parents(visit.id)
		for _, parent := range slices.Backward(parents) {
			stack = append(stack, verbLookupVisit{id: parent, from: from, depth: visit.depth + 1})
		}
	}
	return visits
}

// AncestryCommand shows the full parent chain
func AncestryCommand(out, errOut io.Writer, store *dbstore.Store, spec string) error {
	objID, err := parseObjID(spec)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return errors.New("inspection failed")
	}

	obj, ok := store.Get(objID)
	if !ok {
		fmt.Fprintf(errOut, "Error: object #%d not found\n", objID)
		return errors.New("inspection failed")
	}

	fmt.Fprintf(out, "=== Ancestry for #%d (%s) ===\n\n", objID, obj.Name)

	current := objID
	visited := make(map[types.ObjID]bool)
	depth := 0

	for {
		if visited[current] {
			fmt.Fprintf(out, "%s[CYCLE DETECTED: #%d already visited]\n", strings.Repeat("  ", depth), current)
			break
		}
		visited[current] = true

		currentObj, ok := store.Get(current)
		if !ok {
			fmt.Fprintf(out, "%s#%d (NOT FOUND)\n", strings.Repeat("  ", depth), current)
			break
		}

		indent := strings.Repeat("  ", depth)
		fmt.Fprintf(out, "%s#%d - %s\n", indent, current, currentObj.Name)
		fmt.Fprintf(out, "%s       owner=#%d, verbs=%d, props=%d\n",
			indent, currentObj.Owner, currentObj.VerbCount, currentObj.PropertyCount)

		currentParents, _ := store.DirectTxn().Parents(current)
		if len(currentParents) == 0 {
			fmt.Fprintf(out, "%s       (root object - no parent)\n", indent)
			break
		}

		if len(currentParents) > 1 {
			fmt.Fprintf(out, "%s       (multiple parents: ", indent)
			for i, p := range currentParents {
				if i > 0 {
					fmt.Fprint(out, ", ")
				}
				fmt.Fprintf(out, "#%d", p)
			}
			fmt.Fprintln(out, ")")
			// For now, just follow the first parent
			fmt.Fprintf(out, "%s       (following first parent #%d)\n", indent, currentParents[0])
		}

		current = currentParents[0]
		depth++

		// Safety limit
		if depth > 100 {
			fmt.Fprintf(out, "%s[DEPTH LIMIT REACHED]\n", strings.Repeat("  ", depth))
			break
		}
	}

	fmt.Fprintf(out, "\nTotal depth: %d\n", depth)
	return nil
}

func DumpDatabase(source, target string) error {
	return dbformat.WriteVerifiedDump(source, target, dbformat.LoadDatabaseReadOnly)
}

type databaseLoader func(string) (*dbformat.Database, error)
