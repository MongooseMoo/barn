package types

// ForkBody exposes persistence metadata for a live fork descriptor. Executable
// bytecode stays in its owning package, which already depends on types.
// VariableNames returns a read-only view; snapshot callers copy its storage.
type ForkBody interface {
	VariableNames() []string
	FirstLine() int
}

// ForkInfo contains the task context and captured environment for a fork.
type ForkInfo struct {
	Body        ForkBody         // Live descriptor; nil for source-restored queued tasks
	SourceLines []string         // The body's code as a checkpoint saves it; shared, never written through
	FirstLine   int              // First source line from the queued checkpoint header; zero if not restored
	Delay       float64          // MOO delay in seconds before execution
	VarName     string           // Variable to store task ID (empty = anonymous)
	Variables   map[string]Value // Deep copy of variable environment
	ThisObj     ObjID            // this context
	ThisValue   Value            // concrete this value for waif/primitive/anonymous contexts
	Player      ObjID            // player context
	Caller      ObjID            // caller context
	Verb        string           // verb context
	StoredVerb  string           // the enclosing verb's stored names, which queued_tasks() lists
	VerbLoc     ObjID            // object where the enclosing verb is defined
	Debug       bool             // debug flag the fork runs with: the verb's d flag at the fork statement, or the loaded activation line's last number
	VerbNames   []string         // the forking verb's names, for line coverage keys
	CodeInstall *CodeInstall     // the code write the forking verb's code came from, for line coverage
}
