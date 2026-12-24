package builtins

import (
	"bytes"
	cryptorand "crypto/rand"
	"errors"
	"math"
	rand "math/rand/v2"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRandomSupportsEveryInt64RangeWithoutOverflow(t *testing.T) {
	installSharedRandomForTest(t, newRandomGenerator(randomTestSeed(0), cryptorand.Reader))
	ctx := newTestExecution()

	tests := []struct {
		name string
		args []types.Value
		min  int64
		max  int64
	}{
		{name: "no arguments", min: 1, max: math.MaxInt64},
		{name: "zero through max", args: []types.Value{types.NewInt(0), types.NewInt(math.MaxInt64)}, min: 0, max: math.MaxInt64},
		{name: "full int64", args: []types.Value{types.NewInt(math.MinInt64), types.NewInt(math.MaxInt64)}, min: math.MinInt64, max: math.MaxInt64},
		{name: "negative one through max", args: []types.Value{types.NewInt(-1), types.NewInt(math.MaxInt64)}, min: -1, max: math.MaxInt64},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for range 100 {
				result := builtinRandom(ctx, test.args)
				if result.IsError() {
					t.Fatalf("builtinRandom(%v) failed: %v", test.args, result.Error)
				}
				if got := result.Val.Int(); got < test.min || got > test.max {
					t.Fatalf("builtinRandom(%v) = %d, want [%d, %d]", test.args, got, test.min, test.max)
				}
			}
		})
	}

	if result := builtinRandom(ctx, []types.Value{types.NewInt(5), types.NewInt(4)}); !result.IsError() || result.Error != types.E_INVARG {
		t.Fatalf("random(5, 4) = %#v, want E_INVARG", result)
	}
}

type failingEntropyReader struct {
	err error
}

func (r failingEntropyReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

func randomTestSeed(offset byte) [32]byte {
	var seed [32]byte
	for i := range seed {
		seed[i] = byte(i) + offset
	}
	return seed
}

func installSharedRandomForTest(t *testing.T, generator *randomGenerator) {
	t.Helper()
	original := sharedRandom
	sharedRandom = generator
	t.Cleanup(func() {
		sharedRandom = original
	})
}

func requireRandomInt(t *testing.T, ctx *Execution, max int64) int64 {
	t.Helper()
	result := builtinRandom(ctx, []types.Value{types.NewInt(max)})
	if result.IsError() {
		t.Fatalf("random(%d) failed: %v", max, result.Error)
	}
	return result.Val.Int()
}

func TestReseedRandomReturnsZeroAndReseedsIntegerStream(t *testing.T) {
	initialSeed := randomTestSeed(0)
	reseededSeed := randomTestSeed(32)
	installSharedRandomForTest(t, newRandomGenerator(initialSeed, bytes.NewReader(reseededSeed[:])))

	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	result := admitTestBuiltin("reseed_random", ctx, nil)
	if result.IsError() {
		t.Fatalf("reseed_random() failed: %v", result.Error)
	}
	if result.Val.Type() != types.TYPE_INT || result.Val.Int() != 0 {
		t.Fatalf("reseed_random() = %#v, want integer 0", result.Val)
	}

	reference := rand.New(rand.NewChaCha8(reseededSeed))
	if got, want := requireRandomInt(t, ctx, 1_000_000), reference.Int64N(1_000_000)+1; got != want {
		t.Fatalf("first random() draw = %d, want %d from reseeded integer stream", got, want)
	}
}

func TestRandomBorrowRefreshesAndSeparatesStreams(t *testing.T) {
	initialSeed := randomTestSeed(0)
	reseededSeed := randomTestSeed(32)
	generator := newRandomGenerator(initialSeed, bytes.NewReader(reseededSeed[:]))
	first := generator.borrow()
	second := generator.borrow()
	reference := rand.NewChaCha8(initialSeed)
	if got, want := first.source.Uint64(), reference.Uint64(); got != want {
		t.Fatalf("first stream draw = %d, want %d", got, want)
	}
	if got, want := second.source.Uint64(), rand.NewChaCha8(initialSeed).Uint64(); got == want {
		t.Fatalf("second stream repeated first stream draw %d", got)
	}
	if got, want := first.source.Uint64(), reference.Uint64(); got != want {
		t.Fatalf("next first-stream draw = %d, want %d", got, want)
	}
	if err := generator.reseed(); err != nil {
		t.Fatal(err)
	}
	generator.refresh(first)
	reference.Seed(reseededSeed)
	for range 3 {
		if got, want := first.source.Uint64(), reference.Uint64(); got != want {
			t.Fatalf("refreshed stream draw = %d, want %d", got, want)
		}
	}
}

func TestReseedRandomValidatesArityAndAuthority(t *testing.T) {
	wizard := newTestExecution()
	setProgrammerWizard(wizard.Context, true)
	if result := admitTestBuiltin("reseed_random", wizard, []types.Value{types.NewInt(1)}); !result.IsError() || result.Error != types.E_ARGS {
		t.Fatalf("reseed_random(1) = %#v, want E_ARGS", result)
	}

	nonWizard := newTestExecution()
	if result := admitTestBuiltin("reseed_random", nonWizard, nil); !result.IsError() || result.Error != types.E_PERM {
		t.Fatalf("non-wizard reseed_random() = %#v, want E_PERM", result)
	}
}

func TestReseedRandomEntropyFailurePreservesIntegerState(t *testing.T) {
	seed := randomTestSeed(7)
	entropyErr := errors.New("entropy unavailable")
	generator := newRandomGenerator(seed, failingEntropyReader{err: entropyErr})
	installSharedRandomForTest(t, generator)

	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	reference := rand.New(rand.NewChaCha8(seed))

	stream := generator.borrow()
	generation := generator.current.Load()
	if got, want := stream.random.Int64N(1_000_000), reference.Int64N(1_000_000); got != want {
		t.Fatalf("random() before failed reseed = %d, want %d", got, want)
	}
	if result := admitTestBuiltin("reseed_random", ctx, nil); !result.IsError() || result.Error != types.E_INVARG {
		t.Fatalf("reseed_random() with failed entropy = %#v, want E_INVARG", result)
	}
	if generator.current.Load() != generation {
		t.Fatal("failed reseed published a generation")
	}
	generator.refresh(stream)
	if got, want := stream.random.Int64N(1_000_000), reference.Int64N(1_000_000); got != want {
		t.Fatalf("random() after failed reseed = %d, want unchanged-stream draw %d", got, want)
	}
}

func TestReseedRandomLeavesOtherRandomStreamsIndependent(t *testing.T) {
	initialSeed := randomTestSeed(0)
	reseededSeed := randomTestSeed(64)
	generator := newRandomGenerator(initialSeed, bytes.NewReader(reseededSeed[:]))
	installSharedRandomForTest(t, generator)

	cryptoBytes := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	originalCryptoReader := cryptorand.Reader
	cryptorand.Reader = bytes.NewReader(cryptoBytes)
	t.Cleanup(func() {
		cryptorand.Reader = originalCryptoReader
	})

	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	if result := admitTestBuiltin("reseed_random", ctx, nil); result.IsError() {
		t.Fatalf("reseed_random() failed: %v", result.Error)
	}

	reference := rand.New(rand.NewChaCha8(reseededSeed))
	stream := generator.borrow()
	if got, want := stream.random.Int64N(1_000_000), reference.Int64N(1_000_000); got != want {
		t.Fatalf("first random() = %d, want %d", got, want)
	}

	floating := admitTestBuiltin("frandom", ctx, []types.Value{types.NewFloat(1)})
	if floating.IsError() {
		t.Fatalf("frandom() failed: %v", floating.Error)
	}
	if got := floating.Val.Float(); got < 0 || got >= 1 {
		t.Fatalf("frandom(1.0) = %v, want [0, 1)", got)
	}

	randomBytes := admitTestBuiltin("random_bytes", ctx, []types.Value{types.NewInt(int64(len(cryptoBytes)))})
	if randomBytes.IsError() {
		t.Fatalf("random_bytes() failed: %v", randomBytes.Error)
	}
	gotBytes, invalid := decodeBinaryString(randomBytes.Val.Str())
	if invalid {
		t.Fatalf("random_bytes() returned invalid binary string %q", randomBytes.Val.Str())
	}
	if !bytes.Equal(gotBytes, cryptoBytes) {
		t.Fatalf("random_bytes() = %x, want crypto/rand bytes %x", gotBytes, cryptoBytes)
	}

	if got := generator.current.Load().nextStream.Load(); got != 1 {
		t.Fatalf("frandom/random_bytes borrowed an integer stream: initialized %d streams, want 1", got)
	}
	if got, want := stream.random.Int64N(1_000_000), reference.Int64N(1_000_000); got != want {
		t.Fatalf("random() after frandom/random_bytes = %d, want independent-stream draw %d", got, want)
	}
}

func TestRandomAndReseedRandomConcurrentUse(t *testing.T) {
	const workers = 8
	const reseeders = 2
	const iterations = 100
	var entropy []byte
	for i := range reseeders * iterations {
		seed := randomTestSeed(byte(i))
		entropy = append(entropy, seed[:]...)
	}
	generator := newRandomGenerator(randomTestSeed(0), bytes.NewReader(entropy))
	installSharedRandomForTest(t, generator)

	start := make(chan struct{})
	errors := make(chan types.ErrorCode, workers+reseeders)
	var wg sync.WaitGroup

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			ctx := newTestExecution()
			for range iterations {
				if result := builtinRandom(ctx, []types.Value{types.NewInt(1_000_000)}); result.IsError() {
					errors <- result.Error
					return
				}
			}
		}()
	}

	for range reseeders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			ctx := newTestExecution()
			setProgrammerWizard(ctx.Context, true)
			for range iterations {
				if result := admitTestBuiltin("reseed_random", ctx, nil); result.IsError() {
					errors <- result.Error
					return
				}
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errors)

	for errCode := range errors {
		t.Fatalf("concurrent random builtin failed: %v", errCode)
	}
	if got, want := generator.current.Load().number, uint64(1+reseeders*iterations); got != want {
		t.Fatalf("final random generation = %d, want %d", got, want)
	}
}

func BenchmarkIntegerRandomDraws(b *testing.B) {
	generator := newRandomGenerator(randomTestSeed(0), cryptorand.Reader)
	b.ReportAllocs()
	b.RunParallel(func(iterations *testing.PB) {
		for iterations.Next() {
			generator.int64N(1_000_000)
		}
	})
}
