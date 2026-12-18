package builtins

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"hash"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// hmacDigest must equal crypto/hmac for keys shorter than, equal to and
// longer than the 64-byte block, and for messages inside and beyond the
// stack buffer.
func TestHMACDigestMatchesCryptoHMAC(t *testing.T) {
	algos := []struct {
		algo    hashAlgorithm
		newHash func() hash.Hash
	}{{hashSHA1, sha1.New}, {hashSHA256, sha256.New}}
	for _, a := range algos {
		for _, keyLen := range []int{0, 1, 3, 63, 64, 65, 200} {
			for _, dataLen := range []int{0, 1, 43, 55, 56, 64, 192, 255, 256, 257, 600} {
				key := []byte(strings.Repeat("k\x00\xff", keyLen)[:keyLen])
				data := strings.Repeat("The quick brown fox\x00\x80", 40)[:dataLen]
				mac := hmac.New(a.newHash, key)
				mac.Write([]byte(data))
				sum := mac.Sum(nil)
				for _, binaryOutput := range []bool{false, true} {
					want := formatDigest(sum, binaryOutput).Val.Str()
					if got := hmacDigest(a.algo, key, data, binaryOutput); got.Val.Str() != want {
						t.Fatalf("algo %d key %d data %d binary %v string = %q, want %q", a.algo, keyLen, dataLen, binaryOutput, got.Val.Str(), want)
					}
					if got := hmacDigest(a.algo, key, []byte(data), binaryOutput); got.Val.Str() != want {
						t.Fatalf("algo %d key %d data %d binary %v bytes = %q, want %q", a.algo, keyLen, dataLen, binaryOutput, got.Val.Str(), want)
					}
				}
			}
		}
	}
	if got := hmacDigest(hashMD5, nil, "x", false); got.Error != types.E_INVARG {
		t.Fatalf("MD5 HMAC = %v, want E_INVARG", got)
	}
}
