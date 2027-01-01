package server

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/types"
)

// Toast puts each new listener in front of all_slisteners (server.cc
// new_slistener), so listeners() starts with the newest.
func TestListenerInfosNewestFirst(t *testing.T) {
	cm := NewConnectionManager(0)
	t.Cleanup(cm.CloseListeners)
	for object := types.ObjID(1); object <= 6; object++ {
		if _, err := cm.addListener(listener.Spec{Protocol: listener.ProtocolTCP, Interface: "127.0.0.1", Object: object}, true); err != nil {
			t.Fatal(err)
		}
	}
	var objects []types.ObjID
	for _, info := range cm.ListenerInfos() {
		objects = append(objects, info.Object)
	}
	if want := []types.ObjID{6, 5, 4, 3, 2, 1}; !slices.Equal(objects, want) {
		t.Errorf("listener objects = %v, want %v", objects, want)
	}
	objects = nil
	for _, record := range cm.pauseListeners(t.Context()) {
		objects = append(objects, record.object)
	}
	if want := []types.ObjID{1, 2, 3, 4, 5, 6}; !slices.Equal(objects, want) {
		t.Errorf("handed-over listener objects = %v, want %v", objects, want)
	}
}
