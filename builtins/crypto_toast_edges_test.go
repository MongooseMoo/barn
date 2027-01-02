package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCryptMatchesToast(t *testing.T) {
	const bcryptSalt = "KRGxLBS0Lxe3KBCwKxOzLe"
	long := strings.Repeat("a", 512)
	for _, tc := range []struct {
		password, salt, want string
	}{
		// Methods of the system's crypt().
		{"password", "$2b$05$" + bcryptSalt, "$2b$05$" + bcryptSalt + "cZiicb0I73ULt6CxAcKMZThkdBrUFFK"},
		{"password", "$sha1$1000$saltsalt", "$sha1$1000$saltsalt$cUXhu9mXyyvmxuPGkHN4CdqQqyfS"},
		{"password", "$sha1$1000$saltsalt$hash", "$sha1$1000$saltsalt$cUXhu9mXyyvmxuPGkHN4CdqQqyfS"},
		{"password", "$sha1$$saltsalt", "$sha1$0$saltsalt$db.pIqJfQTaJOGgSAH/QisN/IfUW"},
		{"password", "$sha1$1$a", "$sha1$1$a$.gTosO3dniDpTAoJxYgDIqoxFXLj"},
		{"password", "$sha1$+7$a", "$sha1$7$a$le4CdSjphpYRZlYDLNJFQsIxsw3s"},
		// Empty salts.
		{"password", "$1$", "$1$$I2o9Z7NcvQAKp7wyCTlia0"},
		{"password", "$5$rounds=1000$", "$5$rounds=1000$$YwQnHQDOPsCJlryuA75uU221CK6G/vNP6xF0y89gq18"},
		// Salts the system's crypt() refuses.
		{"password", "$2b$4$" + bcryptSalt, "*0"},
		{"password", "$2b$31$short", "*0"},
		{"password", "$sha1$7$", "*0"},
		{"password", "$sha1$7$a-b", "*0"},
		{"password", "$sha1$7x$ab", "*0"},
		{"password", "$sha1$7", "*0"},
		{"password", "$sha1", "*0"},
		{"password", "$9$abc", "*0"},
		{"password", "$1$sa:lt", "*0"},
		{"password", "$1$salt$x!", "*0"},
		{"password", "$5$sa\\lt", "*0"},
		{"password", "$5$rounds=01000$salt", "*0"},
		{"password", "$5$rounds=+1000$salt", "*0"},
		{"password", "$5$rounds=", "*0"},
		{"password", "$5$rounds=salt", "*0"},
		{"password", "$6$rounds=99", "*0"},
		{"password", "$6$rounds=1000", "*0"},
		{"password", "$6$rounds=1000salt", "*0"},
		{"password", "ab:", "*0"},
		{"password", "ab cd", "*0"},
		{"password", "a$", "*0"},
		{"password", "!!", "*0"},
		{"password", "~~", "*0"},
		{"password", "*0", "*1"},
		{"password", "*1", "*0"},
		// It also refuses a password of 512 bytes or more.
		{long, "ab", "*0"},
		{long, "$1$salt", "*0"},
		{long, "$5$salt", "*0"},
		{long, "$6$salt", "*0"},
		{long, "$2b$05$" + bcryptSalt, "*0"},
		{long, "*0", "*1"},
		{long[1:], "ab", "abBUNZY4cR2mg"},
		{long[1:], "$1$salt", "$1$salt$dpArRkCZ1HjCW3ASuKw6k0"},
		{long[1:], "$5$salt", "$5$salt$2FUznUDcll82P8L4OB2Aw8c7dBp/lwekrWP2/TAhbj0"},
		// Toast hashes this one itself, without that limit.
		{long, "$2a$05$" + bcryptSalt, "$2a$05$" + bcryptSalt + "lpu.XiFXoXJRmBMwI2Tqv7ZeM0isdbG"},
	} {
		got, err := cryptPasswordWithPerm(tc.password, tc.salt, true)
		if err != types.E_NONE || got != tc.want {
			t.Errorf("crypt(%d bytes, %q) = %q, %s; want %q", len(tc.password), tc.salt, got, err, tc.want)
		}
	}
}

// One argument, or a salt shorter than two bytes, gives a random DES salt.
func TestCryptShortSaltIsRandomDES(t *testing.T) {
	for _, salt := range []string{"", "$", "x"} {
		got, err := cryptPasswordWithPerm("password", salt, true)
		if err != types.E_NONE || len(got) != 13 {
			t.Errorf("crypt with salt %q = %q, %s; want 13 characters", salt, got, err)
		}
	}
}

func TestCryptoErrorsMatchToast(t *testing.T) {
	str, num := types.NewStr, types.NewInt
	const random = "1234567890123456"
	for _, tc := range []struct {
		name    string
		args    []types.Value
		wizard  bool
		code    types.ErrorCode
		message string // "" is the code's default message
		value   types.Value
	}{
		{"crypt", []types.Value{str("pw"), str("$5$salt$hash")}, true, types.E_INVARG, "Invalid salt", str("$5$salt$hash")},
		{"crypt", []types.Value{str("pw"), str("$5$rounds=999$salt")}, true, types.E_INVARG, "Invalid salt", str("$5$rounds=999$salt")},
		{"crypt", []types.Value{str("pw"), str("$5$rounds=1000000000$salt")}, true, types.E_INVARG, "Invalid salt", str("$5$rounds=1000000000$salt")},
		{"crypt", []types.Value{str("pw"), str("$5$rounds=1000x$salt")}, true, types.E_INVARG, "Invalid salt", str("$5$rounds=1000x$salt")},
		{"crypt", []types.Value{str("pw"), str("$2a$05$KRGxLBS0Lxe3KBCwKxOzLe$")}, true, types.E_INVARG, "Invalid salt", str("$2a$05$KRGxLBS0Lxe3KBCwKxOzLe$")},
		{"crypt", []types.Value{str("pw"), str("a1bcd")}, true, types.E_INVARG, "Invalid salt", str("a1bcd")},
		{"crypt", []types.Value{str("pw"), str("a5b")}, true, types.E_INVARG, "Invalid salt", str("a5b")},
		{"crypt", []types.Value{str("pw"), str("$1a")}, true, types.E_INVARG, "Invalid salt", str("$1a")},
		// A bcrypt salt is 22 encoded characters, never 16 raw bytes.
		{"crypt", []types.Value{str("pw"), str("$2a$05$" + random)}, true, types.E_INVARG, "", types.Value{}},
		{"crypt", []types.Value{str("pw"), str("$2y$04$$123$56789$12345")}, true, types.E_INVARG, "Invalid salt", str("$2y$04$$123$56789$12345")},
		// An invalid salt is reported before Barn's work limit.
		{"crypt", []types.Value{str("pw"), str("$2a$31$short")}, true, types.E_INVARG, "", types.Value{}},
		{"crypt", []types.Value{str("pw"), str("$2a$06$KRGxLBS0Lxe3KBCwKxOzLe")}, false, types.E_PERM, "Cannot specify non-default strength", num(6)},
		{"crypt", []types.Value{str("pw"), str("$2a$foo")}, false, types.E_PERM, "Cannot specify non-default strength", num(0)},
		{"crypt", []types.Value{str("pw"), str("$6$rounds=6000$saltsalt")}, false, types.E_PERM, "Cannot specify non-default strength", num(6000)},
		{"salt", []types.Value{str("$9$"), str("abcdefgh")}, true, types.E_INVARG, "Invalid prefix", str("$9$")},
		{"salt", []types.Value{str("$1"), str("abcdefgh")}, true, types.E_INVARG, "Invalid prefix", str("$1")},
		{"salt", []types.Value{str("$5$xyz$"), str("abcdef")}, true, types.E_INVARG, "Invalid prefix", str("$5$xyz$")},
		{"salt", []types.Value{str("$2a$99$"), str(random)}, true, types.E_INVARG, "Invalid prefix", str("$2a$99$")},
		{"salt", []types.Value{str("$2b$05$"), str(random)}, true, types.E_INVARG, "Invalid prefix", str("$2b$05$")},
		{"salt", []types.Value{str("!!"), str("~00~01~02")}, true, types.E_INVARG, "Invalid prefix", str("!!")},
		{"salt", []types.Value{str("a"), str("ab")}, true, types.E_INVARG, "Invalid prefix", str("a")},
		{"salt", []types.Value{str("a$"), str("ab")}, true, types.E_INVARG, "Invalid prefix", str("a$")},
		{"salt", []types.Value{str("a1b"), str("~FF~FF")}, true, types.E_INVARG, "Invalid prefix", str("a1b")},
		// The prefix is checked first.
		{"salt", []types.Value{str("~~"), str("~zz")}, true, types.E_INVARG, "Invalid prefix", str("~~")},
		{"salt", []types.Value{str("$2a$05$"), str("~zz")}, true, types.E_INVARG, "Invalid binary input", str("~zz")},
		{"salt", []types.Value{str("$2x$05$"), str(random)}, true, types.E_INVARG, "", types.Value{}},
		{"salt", []types.Value{str(""), str("a")}, true, types.E_INVARG, "", types.Value{}},
		{"random_bytes", []types.Value{num(-1)}, true, types.E_INVARG, "Invalid count", num(-1)},
		{"random_bytes", []types.Value{num(10001)}, true, types.E_INVARG, "Invalid count", num(10001)},
	} {
		ctx := newTestExecution()
		ctx.Session.cacheServerOptionsDefaults()
		setProgrammerWizard(ctx.Context, tc.wizard)
		got := admitTestBuiltin(tc.name, ctx, tc.args)
		if got.Flow != types.FlowException || got.Error != tc.code {
			t.Errorf("%s%v = %+v, want %s", tc.name, tc.args, got, tc.code)
			continue
		}
		want := types.Err(tc.code)
		if tc.message != "" {
			want = types.Raise(types.NewErr(tc.code), tc.message, tc.value)
		}
		if !got.Val.Equal(want.Val) {
			t.Errorf("%s%v raised %v, want %v", tc.name, tc.args, got.Val, want.Val)
		}
	}
}

func TestSaltMatchesToast(t *testing.T) {
	const random = "1234567890123456"
	for _, tc := range []struct{ prefix, input, want string }{
		{"", "ab", "VW"},
		{"bogus", "ab", "VW"},
		{"ab$", "ab", "VW"},
		{"$1$", "abc", "$1$V7qM"},
		{"$1$", "abcde", "$1$V7qM"},
		{"$1$zzz$", "abcdefghijkl", "$1$V7qMYJaN"},
		{"$5$", "abcd", "$5$V7qM"},
		{"$5$rounds=10000", "abcdef", "$5$V7qMYJaN"},
		{"$5$rounds=+2000$", "abcdef", "$5$rounds=2000$V7qMYJaN"},
		{"$6$rounds= 02000$", "abcdef", "$6$rounds=2000$V7qMYJaN"},
		{"$2a$foo", random, "$2a$05$KRGxLBS0Lxe3KBCwKxOzLe"},
		{"$2a$10", random, "$2a$05$KRGxLBS0Lxe3KBCwKxOzLe"},
		{"$2y$+10$", random, "$2y$10$KRGxLBS0Lxe3KBCwKxOzLe"},
	} {
		got := admitTestBuiltin("salt", newTestExecution(), []types.Value{types.NewStr(tc.prefix), types.NewStr(tc.input)})
		if got.IsError() || got.Val.Str() != tc.want {
			t.Errorf("salt(%q, %q) = %+v, want %q", tc.prefix, tc.input, got, tc.want)
		}
	}
}

func TestBinaryDigestInputLimit(t *testing.T) {
	fits, over := types.NewStr(strings.Repeat("~61", 1021)), types.NewStr(strings.Repeat("~61", 1022))
	key := types.NewStr("k")
	for _, tc := range []struct {
		name string
		args []types.Value
		want types.ErrorCode
	}{
		{"binary_hash", []types.Value{fits}, types.E_NONE},
		{"binary_hash", []types.Value{over}, types.E_QUOTA},
		{"binary_hash", []types.Value{over, types.NewStr("unknown")}, types.E_QUOTA},
		{"binary_hash", []types.Value{types.NewStr(over.Str() + "~zz")}, types.E_QUOTA},
		{"binary_hash", []types.Value{types.NewStr("~zz" + over.Str())}, types.E_INVARG},
		{"binary_hmac", []types.Value{over, key}, types.E_QUOTA},
		{"binary_hmac", []types.Value{key, over}, types.E_QUOTA},
		{"binary_hmac", []types.Value{fits, fits}, types.E_NONE},
		{"string_hmac", []types.Value{key, over}, types.E_QUOTA},
		{"string_hmac", []types.Value{over, key}, types.E_NONE},
		{"value_hmac", []types.Value{key, over}, types.E_QUOTA},
	} {
		ctx := newTestExecution()
		ctx.PendingEffects = []task.PendingEffect{{
			Kind:          task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{MaxStringConcat: 1021, MaxConcatCatchable: true},
		}}
		if got := admitTestBuiltin(tc.name, ctx, tc.args); got.Error != tc.want {
			t.Errorf("%s with arguments of %d and more bytes: %v, want %v", tc.name, len(tc.args[0].Str()), got.Error, tc.want)
		}
	}
}
