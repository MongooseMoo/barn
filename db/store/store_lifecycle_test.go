package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's db_init_object leaves 0 in an anonymous object's last_move.
func TestAnonymousObjectHasZeroLastMove(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	id, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject = %v", errCode)
	}
	if value, _ := store.DirectTxn().LastMove(id); value.Type() != types.TYPE_INT || value.Int() != 0 {
		t.Fatalf("last_move = %v, want 0", value)
	}
}
