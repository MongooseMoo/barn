package argon2

import (
	"bytes"
	"testing"

	upstream "golang.org/x/crypto/argon2"
)

// Every output must equal golang.org/x/crypto/argon2's. The cases interleave
// memory sizes so pooled memory left by a larger call is reused by a smaller
// one and the reverse, with one lane and several.
func TestIDKeyMatchesUpstream(t *testing.T) {
	cases := []struct {
		time, memory uint32
		threads      uint8
		keyLen       uint32
	}{
		{1, 1024, 1, 32},
		{3, 4096, 1, 32},
		{1, 8, 1, 32},
		{2, 1024, 4, 32},
		{1, 64, 1, 16},
		{1, 1023, 3, 80},
		{4, 2048, 2, 32},
		{1, 1024, 1, 32},
		{2, 37, 1, 64},
		{1, 4096, 255, 32},
	}
	for round := 0; round < 2; round++ {
		for _, c := range cases {
			for _, pw := range []string{"", "password", "pässwörd with a longer tail than one block?"} {
				salt := []byte("saltsaltsalt")
				got := IDKey([]byte(pw), salt, c.time, c.memory, c.threads, c.keyLen)
				want := upstream.IDKey([]byte(pw), salt, c.time, c.memory, c.threads, c.keyLen)
				if !bytes.Equal(got, want) {
					t.Fatalf("IDKey(%q, t=%d, m=%d, p=%d, len=%d) = %x, want %x", pw, c.time, c.memory, c.threads, c.keyLen, got, want)
				}
			}
		}
	}
}

func BenchmarkIDKey(b *testing.B) {
	pw, salt := []byte("password"), []byte("saltsaltsalt")
	b.Run("barn", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			IDKey(pw, salt, 1, 1024, 1, 32)
		}
	})
	b.Run("upstream", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			upstream.IDKey(pw, salt, 1, 1024, 1, 32)
		}
	})
}
