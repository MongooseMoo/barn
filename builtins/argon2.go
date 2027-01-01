package builtins

import (
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/internal/argon2"
	"github.com/MongooseMoo/barn/types"
)

// Bound the cost of one call while admitting RFC 9106's 64 MiB profile.
const (
	maxArgon2Memory     = 64 * 1024 // KiB
	maxArgon2Iterations = 10
)

// argon2Costs checks the costs in the order libargon2 does. A library validation
// error is a normal MOO error map, unlike a policy error, which has no message.
// A cost that C would narrow to 32 bits is out of policy.
func argon2Costs(memory, iterations, lanes int64) (string, bool) {
	switch {
	case uint64(memory) > math.MaxUint32 || uint64(iterations) > math.MaxUint32 || uint64(lanes) > math.MaxUint32:
		return "", false
	case memory < 8 || uint32(memory) < 8*uint32(lanes):
		return "Memory cost is too small", false
	case iterations == 0:
		return "Time cost is too small", false
	case lanes == 0:
		return "Too few lanes", false
	case lanes > 0xFFFFFF:
		return "Too many lanes", false
	case memory > maxArgon2Memory || iterations > maxArgon2Iterations || lanes > math.MaxUint8:
		return "", false
	}
	return "", true
}

func builtinArgon2(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) < 2 || len(args) > 5 {
		return types.Err(types.E_ARGS)
	}
	password := args[0]
	if password.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	s := args[1]
	if s.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	salt := []byte(s.Str())

	t := int64(3)
	m := int64(4 * 1024)
	p := int64(1)
	if len(args) >= 3 {
		iterVal := args[2]
		if iterVal.Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		t = iterVal.Int()
	}
	if len(args) >= 4 {
		memVal := args[3]
		if memVal.Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		m = memVal.Int()
	}
	if len(args) == 5 {
		parallelVal := args[4]
		if parallelVal.Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		p = parallelVal.Int()
	}
	if len(salt) < 8 {
		return errorMap(types.E_INVIND, "Salt is too short")
	}
	if message, ok := argon2Costs(m, t, p); !ok {
		if message != "" {
			return errorMap(types.E_INVIND, message)
		}
		return types.Err(types.E_INVARG)
	}

	const keyLen = uint32(32)
	h := argon2.IDKey([]byte(password.Str()), salt, uint32(t), uint32(m), uint8(p), keyLen)
	encoded := fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", m, t, p,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(h),
	)
	return types.Ok(types.NewStr(encoded))
}

func parseArgon2Hash(encoded string) (uint32, uint32, uint8, []byte, []byte, error) {
	parts := strings.SplitN(encoded, "$", 6)
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" {
		return 0, 0, 0, nil, nil, fmt.Errorf("invalid")
	}
	params := strings.SplitN(parts[3], ",", 3)
	if len(params) != 3 {
		return 0, 0, 0, nil, nil, fmt.Errorf("invalid")
	}
	memory, hasMemory := strings.CutPrefix(params[0], "m=")
	iterations, hasIterations := strings.CutPrefix(params[1], "t=")
	lanes, hasLanes := strings.CutPrefix(params[2], "p=")
	if !hasMemory || !hasIterations || !hasLanes {
		return 0, 0, 0, nil, nil, fmt.Errorf("invalid Argon2 cost fields")
	}
	m64, err := strconv.ParseUint(memory, 10, 32)
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	t64, err := strconv.ParseUint(iterations, 10, 32)
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	p64, err := strconv.ParseUint(lanes, 10, 8)
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	if _, ok := argon2Costs(int64(m64), int64(t64), int64(p64)); !ok {
		return 0, 0, 0, nil, nil, fmt.Errorf("Argon2 costs out of range")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	if len(salt) < 8 {
		return 0, 0, 0, nil, nil, fmt.Errorf("invalid Argon2 salt length")
	}
	hash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return 0, 0, 0, nil, nil, err
	}
	if len(hash) == 0 || uint64(len(hash)) > math.MaxUint32 {
		return 0, 0, 0, nil, nil, fmt.Errorf("invalid Argon2 hash length")
	}
	return uint32(m64), uint32(t64), uint8(p64), salt, hash, nil
}

func builtinArgon2Verify(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	a := args[0]
	b := args[1]
	ok1 := a.Type() == types.TYPE_STR
	ok2 := b.Type() == types.TYPE_STR
	if !ok1 || !ok2 {
		return types.Err(types.E_TYPE)
	}
	hashStr := a.Str()
	password := b.Str()
	m, t, p, salt, expected, err := parseArgon2Hash(hashStr)
	if err != nil {
		return types.Ok(types.NewInt(0))
	}
	actual := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(expected)))
	if subtle.ConstantTimeCompare(actual, expected) == 1 {
		return types.Ok(types.NewInt(1))
	}
	return types.Ok(types.NewInt(0))
}

func argon2Descriptors() []Descriptor {
	return []Descriptor{
		function("argon2", Ambient, builtinArgon2, 2, 5, 2, 2, 0, 0, 0),
		function("argon2_verify", Ambient, builtinArgon2Verify, 2, 2, 2, 2),
	}
}
