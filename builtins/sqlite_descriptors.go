package builtins

import "github.com/MongooseMoo/barn/config"

// sqliteDescriptors keeps the sqlite family's historical bytecode IDs in every
// build. A build without the SQLite driver (GOOS=tamago, sqlite_tamago.go)
// has nil implementations, and each ID is left unused, as spellcheck does
// without a dictionary.
func sqliteDescriptors() []Descriptor {
	descriptors := []Descriptor{
		function("sqlite_open", Ambient, builtinSqliteOpen, 1, 2, 2, 0).withEffect(Irreversible, SplitSlice).withCapability(config.SQLite),
		function("sqlite_close", Ambient, builtinSqliteClose, 1, 1, 0).withEffect(ImplementationOwned, SplitSlice).withCapability(config.SQLite),
		function("sqlite_handles", Ambient, builtinSqliteHandles, 0, 0).withCapability(config.SQLite).repeatable(),
		function("sqlite_info", Ambient, builtinSqliteInfo, 1, 1, 0).withCapability(config.SQLite),
		function("sqlite_query", Ambient, builtinSqliteQuery, 2, 3, 0, 2, -1).withEffect(ImplementationOwned, SplitSlice).withCapability(config.SQLite),
		function("sqlite_execute", Ambient, builtinSqliteExecute, 3, 3, 0, 2, 4).withEffect(ImplementationOwned, SplitSlice).withCapability(config.SQLite),
		function("sqlite_last_insert_row_id", Ambient, builtinSqliteLastInsertRowID, 1, 1, 0).withCapability(config.SQLite),
		function("sqlite_limit", Ambient, builtinSqliteLimit, 3, 3, 0, -1, 0).withEffect(Irreversible, SplitSlice).withCapability(config.SQLite),
		function("sqlite_interrupt", Ambient, builtinSqliteInterrupt, 1, 1, 0).withEffect(Irreversible, SplitSlice).withCapability(config.SQLite),
	}
	for i := range descriptors {
		descriptors[i].unavailable = descriptors[i].Implementation == nil
	}
	return descriptors
}
