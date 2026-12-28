//go:build !opprofile

package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
)

func startOpProfile(t *testing.T, prefix string, _ int, _ *builtins.Registry) func() {
	if prefix != "" {
		t.Fatal("BARN_MONGOOSE_OPPROFILE needs a build with -tags opprofile")
	}
	return func() {}
}
