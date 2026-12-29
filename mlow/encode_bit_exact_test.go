package mlow

import (
	"crypto/sha256"
	"encoding/hex"
	"math/rand"
	"runtime"
	"testing"
)

// TestMlowEncodeBitExact locks the encoded bytes of 50 deterministic frames so
// allocation/scratch refactors in the encoder path cannot drift the output.
// amd64 and arm64 hashes differ because CELP float ops fuse differently on
// arm64; each is locked to its pre-scratch output.
func TestMlowEncodeBitExact(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	frames := make([][]float32, 50)
	for i := range frames {
		frames[i] = perfSignal(i, rng)
	}
	enc := NewMlowEncoder()
	h := sha256.New()
	for i, frame := range frames {
		encoded, err := enc.Encode(frame)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		h.Write(encoded)
	}
	var want string
	switch runtime.GOARCH {
	case "amd64":
		want = "9c103880f65157bfad13d1f61ea38ec14bbb9ed56625cf6b65e2c13e9214edde"
	case "arm64":
		want = "2232953307761ba1df72ec52afe055f86e27316704fc902cc2b6d2af9d3873bb"
	default:
		t.Skipf("no golden encode hash for GOARCH=%s", runtime.GOARCH)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		t.Fatalf("encoded frame hash = %s, want %s", got, want)
	}
}
