package command

import (
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// ParsePlayerCommand parses input exactly as a player's command line and
// resolves direct and indirect object strings against that player's context.
func ParsePlayerCommand(store *dbstore.Store, player types.ObjID, location types.ObjID, input string) *ParsedCommand {
	cmd := ParseCommand(input)
	cmd.ResolveObjects(store.DirectTxn(), player, location)
	return cmd
}

// ResolveObjects matches both arguments against the same inventory and room.
func (cmd *ParsedCommand) ResolveObjects(tx *dbstore.StoreTxn, player, location types.ObjID) {
	if cmd == nil {
		return
	}
	m := objectMatcher{tx: tx, player: player, location: location}
	if cmd.Dobjstr != "" {
		cmd.Dobj = m.match(cmd.Dobjstr)
	}
	if cmd.Iobjstr != "" {
		cmd.Iobj = m.match(cmd.Iobjstr)
	}
}
