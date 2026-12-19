//go:build tamago

package builtins

// The SQLite driver (modernc.org/sqlite) runs on modernc.org/libc, which has
// no GOOS=tamago port, so a bare-metal build has no sqlite_* implementations
// and sqliteDescriptors leaves their bytecode IDs unused.
var (
	builtinSqliteOpen            BuiltinFunc
	builtinSqliteClose           BuiltinFunc
	builtinSqliteHandles         BuiltinFunc
	builtinSqliteInfo            BuiltinFunc
	builtinSqliteQuery           BuiltinFunc
	builtinSqliteExecute         BuiltinFunc
	builtinSqliteLastInsertRowID BuiltinFunc
	builtinSqliteLimit           BuiltinFunc
	builtinSqliteInterrupt       BuiltinFunc
)
