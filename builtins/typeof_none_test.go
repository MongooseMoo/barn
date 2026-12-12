package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's typeof() of ^ or $ on an empty map is 6, its TYPE_NONE (WSL Toast
// oracle, ToastStunt 2.8.0_7; issue #2145). Barn carries that value as Unbound.
func TestTypeofUnboundIsToastNone(t *testing.T) {
	if got := typeOfValue(types.Unbound); !got.Equal(types.NewInt(6)) {
		t.Fatalf("typeOfValue(Unbound) = %v, want 6", got)
	}
	if got := typeOfValue(types.NewInt(0)); !got.Equal(types.NewInt(0)) {
		t.Fatalf("typeOfValue(0) = %v, want 0", got)
	}
}
