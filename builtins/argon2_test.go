package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestArgon2RejectsInvalidCosts(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	for _, tc := range []struct {
		name                      string
		iterations, memory, lanes int64
	}{
		{"negative iterations", -1, 64, 1},
		{"iterations that would narrow to one", 1<<32 + 1, 64, 1},
		{"negative memory", 1, -1, 1},
		{"memory that would narrow to 64", 1, 1<<32 + 64, 1},
		{"negative lanes", 1, 64, -1},
		{"excess lanes", 1, 2048, 256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := builtinArgon2(ctx, []types.Value{
				types.NewStr("pw"), types.NewStr("saltsalt"),
				types.NewInt(tc.iterations), types.NewInt(tc.memory), types.NewInt(tc.lanes),
			})
			if got.Flow != types.FlowException || got.Error != types.E_INVARG {
				t.Fatalf("argon2 flow %v, error %v, want E_INVARG", got.Flow, got.Error)
			}
		})
	}
}

func TestArgon2ValidationMaps(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	for _, tc := range []struct {
		salt                      string
		iterations, memory, lanes int64
		message                   string
	}{
		{"x", 3, 4096, 1, "Salt is too short"},
		{"saltsalt", 0, 64, 1, "Time cost is too small"},
		{"saltsalt", 1, 0, 1, "Memory cost is too small"},
		{"saltsalt", 1, 7, 1, "Memory cost is too small"},
		{"saltsalt", 1, 8, 2, "Memory cost is too small"},
		{"saltsalt", 1, 64, 0, "Too few lanes"},
		// Toast's library reports these before Barn's own limits apply.
		{"saltsalt", 1, 1024, 300, "Memory cost is too small"},
		{"saltsalt", 0, 70000, 1, "Time cost is too small"},
		{"saltsalt", 1, 70000, 0, "Too few lanes"},
		{"saltsalt", 1, 64, 1 << 29, "Too many lanes"},
	} {
		got := builtinArgon2(ctx, []types.Value{
			types.NewStr("a"), types.NewStr(tc.salt), types.NewInt(tc.iterations),
			types.NewInt(tc.memory), types.NewInt(tc.lanes),
		})
		if !got.IsNormal() || !got.Val.Equal(errorMap(types.E_INVIND, tc.message).Val) {
			t.Errorf("%+v returned %v", tc, got)
		}
	}
}

func TestArgon2RejectsInvalidHashes(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	const prefix = "$argon2id$v=19$"
	const suffix = "$c2FsdHNhbHQ$aGFzaA"
	for _, tc := range []struct {
		name, hash string
	}{
		{"zero iterations", prefix + "m=64,t=0,p=1" + suffix},
		{"zero lanes", prefix + "m=64,t=1,p=0" + suffix},
		{"zero memory", prefix + "m=0,t=1,p=1" + suffix},
		{"below minimum", prefix + "m=7,t=1,p=1" + suffix},
		{"below lane minimum", prefix + "m=15,t=1,p=2" + suffix},
		{"short salt", prefix + "m=64,t=1,p=1$eA$aGFzaA"},
		{"excess memory", prefix + "m=65537,t=1,p=1" + suffix},
		{"excess iterations", prefix + "m=64,t=11,p=1" + suffix},
		{"excess lanes", prefix + "m=64,t=1,p=256" + suffix},
		{"missing memory field name", prefix + "64,t=1,p=1" + suffix},
		{"missing iterations field name", prefix + "m=64,1,p=1" + suffix},
		{"missing lanes field name", prefix + "m=64,t=1,1" + suffix},
		{"unknown version", "$argon2id$v=16$m=64,t=1,p=1" + suffix},
		{"leading text", "text" + prefix + "m=64,t=1,p=1" + suffix},
		{"empty digest", prefix + "m=64,t=1,p=1$c2FsdHNhbHQ$"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Check parsing first so a validation regression cannot start key derivation.
			if _, _, _, _, _, err := parseArgon2Hash(tc.hash); err == nil {
				t.Fatal("parseArgon2Hash accepted an invalid hash")
			}
			got := builtinArgon2Verify(ctx, []types.Value{types.NewStr(tc.hash), types.NewStr("pw")})
			if !got.IsNormal() || got.Val.Int() != 0 {
				t.Fatalf("argon2_verify flow %v, error %v, value %v, want 0", got.Flow, got.Error, got.Val)
			}
		})
	}
}

func TestArgon2VerifyExistingHash(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	const hash = "$argon2id$v=19$m=4096,t=3,p=1$c29tZXNhbHQxMjM0NTY3OA$aMxacoOi/qjIgJYiWQiFwZWIushzpAiw6eVJ9Fc/7jE"
	for _, tc := range []struct {
		name, first, second string
		want                int64
	}{
		{"hash first", hash, "pw", 1},
		{"password first", "pw", hash, 0},
		{"wrong password", hash, "wrong", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := builtinArgon2Verify(ctx, []types.Value{types.NewStr(tc.first), types.NewStr(tc.second)})
			if !got.IsNormal() || got.Val.Int() != tc.want {
				t.Fatalf("argon2_verify flow %v, error %v, value %v, want %d", got.Flow, got.Error, got.Val, tc.want)
			}
		})
	}
}
