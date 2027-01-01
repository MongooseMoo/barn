//go:build !tamago

package builtins

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"

	"modernc.org/libc"
	"modernc.org/sqlite" // registers the "sqlite" database/sql driver
	sqlite3 "modernc.org/sqlite/lib"
	_ "modernc.org/sqlite/vec" // registers vec0 and the vector SQL functions
)

type sqliteActivity = dbstore.SQLiteActivity

type sqliteHandle struct {
	id      int64
	path    string
	options int64 // sqlite_open's option bits (sqlite_raw.go)
	runtime *sessionRuntime
	db      *sql.DB
	conn    *sql.Conn
	rawDB   uintptr // the connection's sqlite3*, for interrupt and limits
	rawTLS  *libc.TLS
	// The active operation owns the SQLite workspace and cached statements.
	databases        sqliteDatabases
	preparation      sqlitePreparation
	prepareWorkspace uintptr
	statements       []sqliteCachedStatement // least to most recently used
	// limits are the values Toast's library would hold (sqlite_raw.go); the
	// connection holds them too, bounded by modernc's compiled limits.
	limits    map[int64]int64
	mu        sync.Mutex
	cond      *sync.Cond
	activeOps int
	// threaded counts the threaded statements that are running or waiting for
	// the operation slot: Toast's locks.
	threaded int
	closed   bool
}

var sqliteLimitNames = map[string]int64{
	"LIMIT_LENGTH":              0,
	"LIMIT_SQL_LENGTH":          1,
	"LIMIT_COLUMN":              2,
	"LIMIT_EXPR_DEPTH":          3,
	"LIMIT_COMPOUND_SELECT":     4,
	"LIMIT_VDBE_OP":             5,
	"LIMIT_FUNCTION_ARG":        6,
	"LIMIT_ATTACHED":            7,
	"LIMIT_LIKE_PATTERN_LENGTH": 8,
	"LIMIT_VARIABLE_NUMBER":     9,
	"LIMIT_TRIGGER_DEPTH":       10,
	"LIMIT_WORKER_THREADS":      11,
}

func defaultSQLiteLimits() map[int64]int64 {
	limits := make(map[int64]int64, len(sqliteToastLimitDefaults))
	for category, value := range sqliteToastLimitDefaults {
		limits[int64(category)] = value
	}
	return limits
}

func newSQLiteHandle(id int64, path string, db *sql.DB, conn *sql.Conn) *sqliteHandle {
	handle := &sqliteHandle{
		id:      id,
		path:    path,
		options: sqliteDefaultOptions,
		db:      db,
		conn:    conn,
		limits:  defaultSQLiteLimits(),
	}
	handle.cond = sync.NewCond(&handle.mu)
	return handle
}

// sqliteHandleNumber is Toast's "int index = arglist.v.list[1].v.num".
func sqliteHandleNumber(v types.Value) int32 { return int32(v.Int()) }

// sqliteInvalidHandle is the error bf_sqlite_close and bf_sqlite_interrupt
// raise for a handle that is not open (sqlite.cc:302, 643).
func sqliteInvalidHandle(v types.Value) types.Result {
	return types.Raise(types.NewErr(types.E_INVARG), "Invalid database handle", types.NewInt(int64(sqliteHandleNumber(v))))
}

func getSQLiteHandle(ctx *Execution, v types.Value) (*sqliteHandle, types.ErrorCode) {
	if v.Type() != types.TYPE_INT {
		return nil, types.E_TYPE
	}

	ctx.Session.runtime.sqlite.mu.Lock()
	handle := ctx.Session.runtime.sqlite.handles[int64(sqliteHandleNumber(v))]
	ctx.Session.runtime.sqlite.mu.Unlock()
	if handle == nil {
		return nil, types.E_INVARG
	}
	return handle, types.E_NONE
}

func beginSQLiteOperation(handle *sqliteHandle) bool {
	handle.mu.Lock()
	defer handle.mu.Unlock()

	for handle.activeOps > 0 && !handle.closed {
		handle.cond.Wait()
	}
	if handle.closed {
		return false
	}
	handle.activeOps = 1
	return true
}

func endSQLiteOperation(handle *sqliteHandle) {
	handle.mu.Lock()
	handle.activeOps = 0
	handle.cond.Broadcast()
	handle.mu.Unlock()
}

// sqliteExecOrQuery runs sqlText on handle. With readOnly set it runs it only
// if it is shareable (sqlite_readonly.go) and the handle is open, and otherwise
// returns ran false having run nothing; epoch is the store's external write
// epoch loaded before the statement ran. Without readOnly every statement
// runs, and one that is not shareable moves the epoch once it has run, before
// the handle is released. A nil store skips both. A list of parameters (even an
// empty one) selects sqlite_execute. Otherwise this is sqlite_query.
func sqliteExecOrQuery(handle *sqliteHandle, sqlText string, params types.Value, includeHeaders bool, id metrics.Identity, store *dbstore.Store, readOnly bool, writer *dbstore.ExternalWriter) (result types.Result, ran bool, epoch sqliteReads) {
	waitStart := time.Now()
	ok := beginSQLiteOperation(handle)
	handleWait := time.Since(waitStart)
	if !ok {
		metrics.ObserveRuntime(metrics.SQLiteHandleWait, id, handleWait, 0)
		return types.Err(types.E_INVARG), !readOnly, epoch
	}
	workStart := time.Now()
	shutDown := false
	defer func() {
		workElapsed := time.Since(workStart)
		// Release the slot before diagnostic logging can perform disk I/O.
		endSQLiteOperation(handle)
		if shutDown {
			_ = closeSQLiteConnection(handle)
		}
		metrics.ObserveRuntime(metrics.SQLiteHandleWait, id, handleWait, 0)
		metrics.ObserveRuntime(metrics.SQLiteWork, id, workElapsed, 0)
	}()

	if handle.rawTLS == nil {
		return types.Ok(types.NewStr(errSQLiteDriverUnreachable.Error())), !readOnly, epoch
	}
	if store != nil {
		epoch = handle.databases.begin(store)
		defer func() { handle.databases.access = sqliteAccess{} }()
	}
	var activity *sqliteActivity
	if store != nil && store.ConflictCensusTracking() {
		activity = &sqliteActivity{}
	}
	if handle.prepareWorkspace != 0 {
		sqliteCWords(handle.prepareWorkspace, 5)[4] &^= sqliteSchemaWrite | sqliteRefreshSchemas
	}
	result, shareable, attachmentRejected := sqliteRunSQL(handle, sqlText, params, includeHeaders, store != nil, readOnly, activity)
	if attachmentRejected {
		// The new attachment is already part of this connection. Retire it
		// before releasing the operation slot so no other caller can use it.
		shutDown = detachSQLiteHandle(handle.runtime, handle)
	}
	if !shareable && readOnly {
		return types.Result{}, false, epoch
	}
	if store != nil {
		epoch = handle.finishSQL(store, writer, shareable, activity, epoch)
	}
	return result, true, epoch
}

var errSQLiteDriverUnreachable = errors.New("SQLite connection is unavailable")

func sqliteExecOrQueryAsync(ctx *Execution, builtin string, handle *sqliteHandle, sqlText string, params types.Value, includeHeaders bool) types.Result {
	if !threadedCallAllowed(ctx) {
		return types.Err(types.E_QUOTA)
	}
	id := runtimeIdentity(ctx)
	store := ctx.Store
	writer := ctx.StoreTxn.CaptureExternalWriter(handle.id)
	if ctx.Task != nil && !threadedCall(ctx) {
		// A read-only statement runs at once and is validated at commit
		// instead (sqlite_readonly.go).
		if sqliteMayReadOptimistically(ctx) {
			if readTxn(ctx).RequireReadTracking() {
				ctx.ConflictRetryRequested = true
				return abortedAttempt()
			}
			if result, ran, epoch := sqliteExecOrQuery(handle, sqlText, params, includeHeaders, id, store, true, nil); ran {
				epoch.record(readTxn(ctx), handle.id)
				return result
			}
		}
		// Row-returning statements can write (WITH, PRAGMA), so protect every
		// other inline statement before entering SQLite or waiting on its handle.
		// A stale attempt must stop before executing any external operation.
		// Threaded operations instead start only after the slice commits.
		if !beginIrreversible(ctx, builtin) {
			return abortedAttempt()
		}
		ctx.IrreversibleSideEffect = true
	}
	operation := func() types.Result {
		result, _, _ := sqliteExecOrQuery(handle, sqlText, params, includeHeaders, id, store, false, writer)
		return result
	}
	if !threadedCall(ctx) {
		return operation()
	}
	lock := func(n int) {
		handle.mu.Lock()
		handle.threaded += n
		handle.mu.Unlock()
	}
	var held []types.Value
	if params.Type() == types.TYPE_LIST {
		held = append(held, params)
	}
	return runInBackgroundStarting(ctx, func() { lock(1) }, func() types.Result {
		defer lock(-1)
		return operation()
	}, held...)
}

// sqliteMayReadOptimistically reports whether an inline read-only statement
// may skip the irreversible-effect boundary: the attempt can still be re-run
// and does not hold the exclusive commit gate. Otherwise the statement takes
// the path every statement took before: across the boundary, or, where the
// boundary is already behind the attempt or the context has none, straight in.
func sqliteMayReadOptimistically(ctx *Execution) bool {
	tc := ctx.Context
	if ctx.Store == nil || tc == nil || tc.BeforeIrreversibleEffect == nil ||
		tc.ConflictRetryRequested || tc.IrreversibleSideEffect || tc.LiveStoreMutated {
		return false
	}
	tx := readTxn(ctx)
	return !tx.IsDirect() && !tx.IsCommitGateExempt()
}

func sqliteLimitCategory(v types.Value) (int64, types.ErrorCode) {
	switch v.Type() {
	case types.TYPE_INT:
		// Toast uses a C int before validating the category.
		category := int64(int32(v.Int()))
		if category < 0 || category >= int64(len(sqliteToastLimitDefaults)) {
			return 0, types.E_INVARG
		}
		return category, types.E_NONE
	case types.TYPE_STR:
		category, ok := sqliteLimitNames[v.Str()]
		if !ok {
			return 0, types.E_INVARG
		}
		return category, types.E_NONE
	default:
		// Toast leaves the category at -1 for any other type (sqlite.cc:600-617).
		return 0, types.E_INVARG
	}
}

var (
	errSQLitePathEscapes  = errors.New("sqlite path escapes files root")
	errSQLiteOpenDeferred = errors.New("unable to open database file")
)

var sqliteSidecarSuffixes = []string{"-journal", "-wal", "-shm"}

type confinedSQLitePath struct {
	root       *os.Root
	realRoot   string
	realParent string
	base       string
	sanitized  string
	openPath   string
	unopenable bool
}

func (p *confinedSQLitePath) close() {
	if p != nil && p.root != nil {
		_ = p.root.Close()
		p.root = nil
	}
}

func isSQLiteSymlinkOrIrregular(mode os.FileMode) bool {
	return mode&(os.ModeSymlink|os.ModeIrregular|os.ModeDevice|os.ModeNamedPipe|os.ModeSocket) != 0
}

func pathWithinRoot(realRoot, target string) bool {
	rel, err := filepath.Rel(realRoot, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func checkSQLiteEntryInRoot(root *os.Root, realRoot, realParent, relPath, baseName string) (isDir bool, err error) {
	info, err := root.Lstat(relPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || isSQLiteSymlinkOrIrregular(info.Mode()) {
		return false, errSQLitePathEscapes
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(realParent, baseName))
	if err != nil || !pathWithinRoot(realRoot, resolved) {
		return false, errSQLitePathEscapes
	}
	return info.IsDir(), nil
}

// prepareConfinedSQLitePath confines a file-backed sqlite_open path to the
// files/ sandbox without replacing SQLite's native OS VFS (preserving native
// file locking and WAL mode). It rejects NUL bytes, symlinks/reparse points on
// every path component and SQLite sidecar (-journal, -wal, -shm), and any
// resolved path outside files/.
func prepareConfinedSQLitePath(rawPath string) (*confinedSQLitePath, types.ErrorCode) {
	// C strings stop at NUL: reject it before any filesystem lookup.
	path, ok := fileIOPath(rawPath)
	if !ok || strings.Contains(rawPath, "\x00") {
		return nil, types.E_INVARG
	}
	// SQLite's VFS drops repeated and trailing slashes too.
	sanitized := filepath.Clean(strings.TrimPrefix(path, "files/"))
	// Toast's sqlite3_open of "files/<path>" cannot create a missing files/:
	// the open fails, and nothing here creates the directory.
	if _, err := os.Lstat("files"); errors.Is(err, os.ErrNotExist) {
		return &confinedSQLitePath{sanitized: sanitized, unopenable: true}, types.E_NONE
	}
	absFiles, err := filepath.Abs("files")
	if err != nil {
		return nil, types.E_FILE
	}
	realRoot, err := filepath.EvalSymlinks(absFiles)
	if err != nil {
		return nil, types.E_FILE
	}
	root, err := os.OpenRoot("files")
	if err != nil {
		return nil, types.E_FILE
	}
	closeRoot := true
	defer func() {
		if closeRoot {
			_ = root.Close()
		}
	}()

	if sanitized == "." {
		closeRoot = false
		return &confinedSQLitePath{
			root:       root,
			realRoot:   realRoot,
			realParent: realRoot,
			sanitized:  sanitized,
			unopenable: true,
		}, types.E_NONE
	}

	parts := strings.Split(filepath.ToSlash(sanitized), "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, types.E_INVARG
		}
	}

	// Walk every parent directory component via os.Root.Lstat so symlinks and
	// Windows reparse points are rejected before SQLite touches the filesystem.
	for i := 0; i < len(parts)-1; i++ {
		prefix := filepath.FromSlash(strings.Join(parts[:i+1], "/"))
		info, err := root.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			closeRoot = false
			return &confinedSQLitePath{
				root:       root,
				realRoot:   realRoot,
				sanitized:  sanitized,
				unopenable: true,
			}, types.E_NONE
		}
		if err != nil || isSQLiteSymlinkOrIrregular(info.Mode()) {
			return nil, types.E_INVARG
		}
		if !info.IsDir() {
			closeRoot = false
			return &confinedSQLitePath{
				root:       root,
				realRoot:   realRoot,
				sanitized:  sanitized,
				unopenable: true,
			}, types.E_NONE
		}
	}

	parentRel := filepath.Dir(sanitized)
	realParent := realRoot
	if parentRel != "." {
		parentRoot, err := root.OpenRoot(parentRel)
		if err != nil {
			return nil, types.E_INVARG
		}
		_ = parentRoot.Close()
		resolvedParent, err := filepath.EvalSymlinks(filepath.Join(realRoot, parentRel))
		if err != nil || !pathWithinRoot(realRoot, resolvedParent) {
			return nil, types.E_INVARG
		}
		realParent = resolvedParent
	}

	base := filepath.Base(sanitized)
	targetIsDir, err := checkSQLiteEntryInRoot(root, realRoot, realParent, sanitized, base)
	if err != nil {
		return nil, types.E_INVARG
	}
	if targetIsDir {
		closeRoot = false
		return &confinedSQLitePath{
			root:       root,
			realRoot:   realRoot,
			realParent: realParent,
			base:       base,
			sanitized:  sanitized,
			unopenable: true,
		}, types.E_NONE
	}
	for _, suffix := range sqliteSidecarSuffixes {
		if _, err := checkSQLiteEntryInRoot(root, realRoot, realParent, sanitized+suffix, base+suffix); err != nil {
			return nil, types.E_INVARG
		}
	}

	openPath := filepath.Join(realParent, base)
	if strings.Contains(openPath, "?") {
		// modernc.org/sqlite takes what follows a '?' as query parameters, even
		// in a plain path. It opens with SQLITE_OPEN_URI, so give it the name as
		// a URI with no '?' left in it. An absolute path is never a URI itself.
		openPath = "file:///" + strings.TrimPrefix(
			strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(filepath.ToSlash(openPath)), "/")
	}

	closeRoot = false
	return &confinedSQLitePath{
		root:       root,
		realRoot:   realRoot,
		realParent: realParent,
		base:       base,
		sanitized:  sanitized,
		openPath:   openPath,
	}, types.E_NONE
}

func (p *confinedSQLitePath) verifyPostOpen() error {
	if _, err := checkSQLiteEntryInRoot(p.root, p.realRoot, p.realParent, p.sanitized, p.base); err != nil {
		return err
	}
	for _, suffix := range sqliteSidecarSuffixes {
		if _, err := checkSQLiteEntryInRoot(p.root, p.realRoot, p.realParent, p.sanitized+suffix, p.base+suffix); err != nil {
			return err
		}
	}
	return nil
}

// sqliteMaxHandles is Toast's SQLITE_MAX_HANDLES (include/sqlite.h), the
// default of $server_options.sqlite_max_handles.
const sqliteMaxHandles = 20

// sqliteOpenError mirrors Toast's make_raise_pack(E_NONE, err, zero) on sqlite3_open failure.
func sqliteOpenError(msg string) types.Result {
	exceptionList := types.NewList([]types.Value{
		types.NewErr(types.E_NONE),
		types.NewStr(msg),
		types.NewInt(0),
	})
	return types.Result{Flow: types.FlowException, Error: types.E_NONE, Val: exceptionList}
}

// sqliteOpenErrorText is the sqlite3_errmsg text of a failed sqlite3_open,
// which the driver decorates.
func sqliteOpenErrorText(err error) string {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return err.Error()
	}
	tls := libc.NewTLS()
	defer tls.Close()
	return libc.GoString(sqlite3.Xsqlite3_errstr(tls, int32(failure.Code())))
}

func builtinSqliteOpen(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) < 1 || len(args) > 2 {
		return types.Err(types.E_ARGS)
	}

	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	path := args[0].Str()
	options := int64(sqliteDefaultOptions)
	if len(args) == 2 {
		if args[1].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		// Toast stores the argument as the option bits (sqlite.cc:261-262).
		options = args[1].Int()
	}

	rt := &ctx.Session.runtime.sqlite
	rt.openMu.Lock()
	defer rt.openMu.Unlock()
	// Toast refuses an open once sqlite_max_handles connections are open,
	// before it resolves the path (sqlite.cc next_handle, bf_sqlite_open). It
	// compares the size_t count with the int option, so a negative option
	// never refuses.
	rt.mu.Lock()
	open := len(rt.handles)
	rt.mu.Unlock()
	if limit := serverIntOption(ctx, "sqlite_max_handles", sqliteMaxHandles); limit >= 0 && int64(open) >= int64(limit) {
		return types.Result{Flow: types.FlowException, Error: types.E_QUOTA, Val: types.NewList([]types.Value{
			types.NewErr(types.E_QUOTA), types.NewStr("Too many database connections open."), types.NewInt(0),
		})}
	}

	// osPath is what the driver opens; path stays the MOO-visible string that
	// sqlite_info() reports and duplicate detection compares.
	osPath := path
	var confined *confinedSQLitePath
	if path != ":memory:" && path != "" {
		var code types.ErrorCode
		confined, code = prepareConfinedSQLitePath(path)
		if code != types.E_NONE {
			return types.Err(code)
		}
		defer confined.close()
		osPath = confined.openPath
		// The reported path is Toast's file_resolve_path output verbatim:
		// file_subdir plus the caller's spelling with one leading "/" removed,
		// forward slashes on every platform. Database code compares this string
		// (Mongoose #3882::is_open checks info["path"] == "files/" + path).
		path = "files/" + strings.TrimPrefix(path, "/")
	}

	// Toast refuses to open a database that is already open at the same
	// resolved path (sqlite.cc database_already_open): E_INVARG carrying the
	// existing handle. ":memory:" databases are never duplicates of each other.
	rt.mu.Lock()
	if path != ":memory:" && path != "" {
		var existing *sqliteHandle
		for _, h := range rt.handles {
			if h.path == path && (existing == nil || h.id < existing.id) {
				existing = h
			}
		}
		if existing != nil {
			rt.mu.Unlock()
			return types.Result{
				Flow:  types.FlowException,
				Error: types.E_INVARG,
				Val: types.NewList([]types.Value{
					types.NewErr(types.E_INVARG),
					types.NewStr(fmt.Sprintf("Database already open with handle: %d", existing.id)),
					types.NewInt(existing.id),
				}),
			}
		}
	}

	// Toast allocates the handle before sqlite3_open and deallocates it when
	// the open fails (sqlite.cc:258-273), so a failed open still uses a number.
	handle := newSQLiteHandle(0, path, nil, nil)
	handle.runtime = ctx.Session.runtime
	handle.options = options
	handle.id = rt.nextID
	rt.nextID++
	// Reserve numbering and preserve Toast's ordering on failed opens.
	// Only the completed connection belongs in the visible handle map.
	rt.order.insert(handle.id)
	rt.mu.Unlock()
	cleanup := func() {
		rt.mu.Lock()
		removeSQLiteHandleLocked(ctx.Session.runtime, handle.id)
		rt.mu.Unlock()
		_ = closeSQLiteConnection(handle)
	}
	fail := func(msg string) types.Result {
		cleanup()
		return sqliteOpenError(msg)
	}

	if confined != nil && confined.unopenable {
		return fail(errSQLiteOpenDeferred.Error())
	}

	db, err := sql.Open("sqlite", osPath)
	if err != nil {
		return fail(sqliteOpenErrorText(err))
	}
	handle.db = db
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	conn, err := db.Conn(context.Background())
	if err != nil {
		return fail(sqliteOpenErrorText(err))
	}
	handle.conn = conn
	// Toast opens with SQLite's 2 MiB default. A larger cache changes no result;
	// it stops each scan of a big database from rereading it through the OS.
	// The pragma reads the schema, which sqlite3_open does not: a file that is
	// locked or not a database still opens, and the first statement reports it.
	_, _ = conn.ExecContext(context.Background(), fmt.Sprintf("PRAGMA cache_size = -%d", ctx.RuntimeOptions.SQLiteCacheSizeKiB()))
	if confined != nil {
		if err := confined.verifyPostOpen(); err != nil {
			cleanup()
			return types.Err(types.E_INVARG)
		}
	}
	if ctx.Store != nil {
		var file os.FileInfo
		if confined != nil {
			file, err = confined.root.Stat(confined.sanitized)
			if err != nil {
				return fail(err.Error())
			}
		}
		handle.databases.main = ctx.Store.SQLiteDatabase(file)
	}
	// The handle owns this pinned connection until close drains its operation
	// slot. Native operations serialize on that slot, with interrupt using its
	// own TLS. The driver connection itself is used only inside Raw.
	if err := conn.Raw(func(driverConn any) error {
		tls, db, ok := sqliteDriverHandles(driverConn)
		if !ok {
			return errSQLiteDriverUnreachable
		}
		handle.rawTLS, handle.rawDB = tls, db
		return sqliteSetUpConnection(tls, db, handle.limits, &ctx.Session.runtime.pcre)
	}); err != nil {
		return fail(err.Error())
	}
	rt.mu.Lock()
	rt.handles[handle.id] = handle
	rt.mu.Unlock()
	return types.Ok(types.NewInt(handle.id))
}

// removeSQLiteHandleLocked forgets a live handle or an in-progress open.
// Numbering restarts when both the registry and reservations are empty.
func removeSQLiteHandleLocked(runtime *sessionRuntime, id int64) {
	rt := &runtime.sqlite
	delete(rt.handles, id)
	rt.order.erase(id)
	if len(rt.order.list) == 0 {
		rt.nextID = 1
	}
}

// detachSQLiteHandle closes the operation gate and claims ownership of the
// connection close. The caller must let any active operation finish first.
func detachSQLiteHandle(runtime *sessionRuntime, handle *sqliteHandle) bool {
	ownsClose := true
	if runtime != nil {
		rt := &runtime.sqlite
		rt.mu.Lock()
		defer rt.mu.Unlock()
		ownsClose = rt.handles[handle.id] == handle
		if ownsClose {
			removeSQLiteHandleLocked(runtime, handle.id)
		}
	}
	// Session shutdown can already own the connection while its operation
	// gate is still open. Close the gate even if shutdown will close SQLite.
	handle.mu.Lock()
	defer handle.mu.Unlock()
	if handle.closed {
		return false
	}
	handle.closed = true
	handle.cond.Broadcast()
	return ownsClose
}

func closeSQLiteConnection(handle *sqliteHandle) error {
	handle.clearSQLiteStatements()
	if handle.prepareWorkspace != 0 {
		sqliteSchemaObservers.Delete(handle.prepareWorkspace + 2*sqliteNativeWord)
		sqlite3.Xsqlite3_set_authorizer(handle.rawTLS, handle.rawDB, 0, 0)
		sqlite3.Xsqlite3_free(handle.rawTLS, handle.prepareWorkspace)
		handle.prepareWorkspace = 0
	}
	var connErr, dbErr error
	if handle.conn != nil {
		connErr = handle.conn.Close()
	}
	if handle.db != nil {
		dbErr = handle.db.Close()
	}
	return errors.Join(connErr, dbErr)
}

func builtinSqliteClose(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}

	handle, code := getSQLiteHandle(ctx, args[0])
	if code != types.E_NONE {
		return sqliteInvalidHandle(args[0])
	}

	runtime := ctx.Session.runtime
	closeHandle := func() types.Result {
		handle.mu.Lock()
		for handle.activeOps > 0 && handle.threaded == 0 && !handle.closed {
			handle.cond.Wait()
		}
		// Another close may already have detached this handle and reused its ID.
		if handle.closed {
			handle.mu.Unlock()
			return sqliteInvalidHandle(args[0])
		}
		if handle.threaded > 0 {
			handle.mu.Unlock()
			return types.Raise(types.NewErr(types.E_PERM), "Handle can't be closed until all worker threads are finished", types.NewInt(0))
		}
		handle.activeOps = 1
		handle.mu.Unlock()
		// Detach before releasing the slot so no other caller can use it.
		owned := detachSQLiteHandle(runtime, handle)
		endSQLiteOperation(handle)
		if !owned {
			return sqliteInvalidHandle(args[0])
		}
		_ = closeSQLiteConnection(handle)
		return types.Ok(types.NewInt(0))
	}

	// Toast closes, or refuses, at once. Only an inline statement of a task
	// running at the same time, which Toast cannot have, is waited for, and
	// not on the task's goroutine.
	handle.mu.Lock()
	wait := handle.activeOps > 0 && handle.threaded == 0
	handle.mu.Unlock()
	if wait && threadedCall(ctx) {
		return runInBackground(ctx, closeHandle)
	}
	// Publish the slice's prefix before detaching the handle.
	if ctx.Context != nil {
		if !beginIrreversible(ctx, "sqlite_close") {
			return abortedAttempt()
		}
		ctx.IrreversibleSideEffect = true
	}
	return closeHandle()
}

func builtinSqliteHandles(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 0 {
		return types.Err(types.E_ARGS)
	}

	// Toast's unordered_map order (handle_order.go).
	rt := &ctx.Session.runtime.sqlite
	rt.mu.Lock()
	out := make([]types.Value, 0, len(rt.handles))
	for _, id := range rt.order.list {
		if _, ok := rt.handles[id]; ok {
			out = append(out, types.NewInt(id))
		}
	}
	rt.mu.Unlock()
	return types.Ok(types.NewList(out))
}

func builtinSqliteInfo(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}

	handle, code := getSQLiteHandle(ctx, args[0])
	if code != types.E_NONE {
		return types.Err(code)
	}

	handle.mu.Lock()
	locks := handle.threaded
	handle.mu.Unlock()

	flag := func(bit int64) types.Value {
		if handle.options&bit != 0 {
			return types.NewInt(1)
		}
		return types.NewInt(0)
	}
	return types.Ok(types.NewMap([][2]types.Value{
		{types.NewStr("path"), types.NewStr(handle.path)},
		{types.NewStr("parse_types"), flag(sqliteParseTypes)},
		{types.NewStr("parse_objects"), flag(sqliteParseObjects)},
		{types.NewStr("sanitize_strings"), flag(sqliteSanitizeStrings)},
		{types.NewStr("locks"), types.NewInt(int64(locks))},
	}))
}

func builtinSqliteQuery(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) < 2 || len(args) > 3 {
		return types.Err(types.E_ARGS)
	}

	handle, code := getSQLiteHandle(ctx, args[0])
	if code == types.E_INVARG {
		// An invalid handle yields the error value, not a raise (Toast).
		return types.Ok(types.NewErr(types.E_INVARG))
	}
	if code != types.E_NONE {
		return types.Err(code)
	}
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	includeHeaders := false
	if len(args) == 3 {
		includeHeaders = args[2].Truthy()
	}
	return sqliteExecOrQueryAsync(ctx, "sqlite_query", handle, args[1].Str(), types.Value{}, includeHeaders)
}

func builtinSqliteExecute(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 3 {
		return types.Err(types.E_ARGS)
	}

	handle, code := getSQLiteHandle(ctx, args[0])
	if code == types.E_INVARG {
		// An invalid handle yields the error value, not a raise (Toast).
		return types.Ok(types.NewErr(types.E_INVARG))
	}
	if code != types.E_NONE {
		return types.Err(code)
	}
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	if args[2].Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}

	return sqliteExecOrQueryAsync(ctx, "sqlite_execute", handle, args[1].Str(), args[2], false)
}

func builtinSqliteLastInsertRowID(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}

	handle, code := getSQLiteHandle(ctx, args[0])
	if code != types.E_NONE {
		return types.Err(code)
	}

	// Toast reads the connection at once. Only a statement in progress on the
	// handle is waited for, and not on the task's goroutine.
	handle.mu.Lock()
	wait := handle.activeOps > 0 || handle.threaded > 0
	handle.mu.Unlock()
	background := wait && threadedCall(ctx)
	// A background read starts after the attempt commits. Only an inline read
	// can add a dependency to the transaction that issued this call.
	store := ctx.Store
	var tx *dbstore.StoreTxn
	if !background && sqliteMayReadOptimistically(ctx) {
		tx = readTxn(ctx)
		if tx.RequireReadTracking() {
			ctx.ConflictRetryRequested = true
			return abortedAttempt()
		}
	}
	read := func() types.Result {
		if !beginSQLiteOperation(handle) {
			return types.Err(types.E_INVARG)
		}
		defer endSQLiteOperation(handle)

		if handle.rawTLS == nil {
			return types.Ok(types.NewStr(errSQLiteDriverUnreachable.Error()))
		}
		if tx != nil {
			// SQLite writers move the epoch before releasing this handle.
			r := handle.databases.begin(store)
			if a := &handle.databases.access; a.before != nil {
				r = handle.observed()
			}
			handle.databases.access = sqliteAccess{}
			r.record(tx, handle.id)
		}
		return types.Ok(types.NewInt(sqlite3.Xsqlite3_last_insert_rowid(handle.rawTLS, handle.rawDB)))
	}
	if background {
		return runInBackground(ctx, read)
	}
	return read()
}

func builtinSqliteLimit(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 3 {
		return types.Err(types.E_ARGS)
	}

	handle, code := getSQLiteHandle(ctx, args[0])
	if code != types.E_NONE {
		return types.Err(code)
	}
	if args[2].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}
	category, code := sqliteLimitCategory(args[1])
	if code != types.E_NONE {
		return types.Err(code)
	}

	handle.mu.Lock()
	defer handle.mu.Unlock()
	// Toast narrows the value before testing whether this is a query.
	newLimit := int64(int32(args[2].Int()))
	if newLimit >= 0 {
		slice := ctx.SliceContext
		if slice != nil && handle.activeOps > 0 && !handle.closed {
			// The scheduler joins this task before session shutdown interrupts
			// SQLite. Wake the setter when the task's slice is cancelled.
			stop := context.AfterFunc(slice, func() {
				handle.mu.Lock()
				handle.cond.Broadcast()
				handle.mu.Unlock()
			})
			defer stop()
		}
		for !handle.closed {
			if slice != nil && slice.Err() != nil {
				return types.Err(types.E_INTRPT)
			}
			if handle.activeOps == 0 {
				break
			}
			handle.cond.Wait()
		}
	}
	if handle.closed {
		return types.Err(types.E_INVARG)
	}
	prior := handle.limits[category]
	if newLimit >= 0 {
		value := sqliteToastLimitValue(category, newLimit)
		if value != prior {
			handle.clearSQLiteStatements()
		}
		handle.limits[category] = value
		sqliteApplyLimit(handle.rawDB, category, value)
	}
	return types.Ok(types.NewInt(prior))
}

func builtinSqliteInterrupt(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}

	handle, code := getSQLiteHandle(ctx, args[0])
	if code != types.E_NONE {
		return sqliteInvalidHandle(args[0])
	}

	// sqlite3_interrupt (sqlite.cc:647): with no statement running, SQLite
	// clears it when the next statement starts.
	handle.mu.Lock()
	sqliteInterruptLocked(handle)
	handle.mu.Unlock()
	return types.Ok(types.NewInt(0))
}
