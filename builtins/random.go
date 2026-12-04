package builtins

import (
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
	rand "math/rand/v2"
	"sync"
	"sync/atomic"
)

type randomGenerator struct {
	reseedMu sync.Mutex
	entropy  io.Reader
	current  atomic.Pointer[randomGeneration]
	streams  sync.Pool
}

type randomGeneration struct {
	seed       [32]byte
	number     uint64
	nextStream atomic.Uint64
}

type randomStream struct {
	source     rand.ChaCha8
	random     *rand.Rand
	generation uint64
}

var sharedRandom = newRandomGenerator(mustRandomSeed(cryptorand.Reader), cryptorand.Reader)

func newRandomGenerator(seed [32]byte, entropy io.Reader) *randomGenerator {
	g := &randomGenerator{entropy: entropy}
	g.current.Store(&randomGeneration{seed: seed, number: 1})
	g.streams.New = func() any {
		stream := new(randomStream)
		stream.random = rand.New(&stream.source)
		return stream
	}
	return g
}

func mustRandomSeed(entropy io.Reader) [32]byte {
	seed, err := randomSeed(entropy)
	if err != nil {
		panic(err)
	}
	return seed
}

func randomSeed(entropy io.Reader) ([32]byte, error) {
	var seed [32]byte
	_, err := io.ReadFull(entropy, seed[:])
	return seed, err
}

func (r *randomGenerator) reseed() error {
	r.reseedMu.Lock()
	defer r.reseedMu.Unlock()

	seed, err := randomSeed(r.entropy)
	if err != nil {
		return err
	}
	r.current.Store(&randomGeneration{seed: seed, number: r.current.Load().number + 1})
	return nil
}

func (r *randomGenerator) borrow() *randomStream {
	stream := r.streams.Get().(*randomStream)
	r.refresh(stream)
	return stream
}

func (r *randomGenerator) refresh(stream *randomStream) {
	generation := r.current.Load()
	if stream.generation == generation.number {
		return
	}
	// The first stream retains the original seed. Each later stream is
	// independently derived, even if the pool has dropped an earlier stream.
	seed := generation.seed
	if ordinal := generation.nextStream.Add(1); ordinal != 1 {
		var material [40]byte
		copy(material[:32], seed[:])
		binary.LittleEndian.PutUint64(material[32:], ordinal)
		seed = sha256.Sum256(material[:])
	}
	stream.source.Seed(seed)
	stream.generation = generation.number
}

func (r *randomGenerator) int64N(n int64) int64 {
	stream := r.borrow()
	value := stream.random.Int64N(n)
	r.streams.Put(stream)
	return value
}

func (r *randomGenerator) uint64N(n uint64) uint64 {
	stream := r.borrow()
	value := stream.random.Uint64N(n)
	r.streams.Put(stream)
	return value
}

func (r *randomGenerator) uint64() uint64 {
	stream := r.borrow()
	value := stream.random.Uint64()
	r.streams.Put(stream)
	return value
}
