package mlow

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"os"
	"testing"
)

// Frames and PCM produced by the original decoder (wasm_derived_*: the shipped WhatsApp Web
// module; the others: the C library). Origin and hashes in testdata/PROVENANCE.md of
// https://github.com/oxidezap/whatsapp-rust/tree/61e6064/wacore/src/voip/mlow/testdata
func TestDecodeMatchesReference(t *testing.T) {
	for _, c := range []struct {
		name, frames, pcm string
		minCorr           float64
	}{
		{"wasm", "wasm_derived_frames.json", "wasm_derived_ref.raw", 0.95},
		{"wasm 120 ms", "wasm_derived_120ms_frames.json", "wasm_derived_120ms_ref.raw", 0.95},
		{"wasm low rate", "wasm_derived_low_rate_frames.json", "wasm_derived_low_rate_ref.raw", 0.95},
		{"wasm rate switch", "wasm_derived_rate_switch_frames.json", "wasm_derived_rate_switch_ref.raw", 0.95},
		{"C dtx off", "mlow_dtx_off_frames.json", "ref_dtx_off_expected.raw", 0.95},
		{"C 120 ms", "mlow_120ms_frames.json", "ref_120ms_expected.raw", 0.95},
	} {
		t.Run(c.name, func(t *testing.T) {
			var frames []string
			loadJSON(t, c.frames, &frames)
			raw, err := os.ReadFile("testdata/" + c.pcm)
			if err != nil {
				t.Fatal(err)
			}
			want := make([]float64, len(raw)/2)
			for i := range want {
				want[i] = float64(int16(binary.LittleEndian.Uint16(raw[2*i:]))) / 32768
			}
			dec := NewMlowDecoder()
			var got []float64
			var inactive [][2]int
			for _, h := range frames {
				frame, err := hex.DecodeString(h)
				if err != nil {
					t.Fatal(err)
				}
				start := len(got)
				for _, v := range dec.Decode(frame) {
					got = append(got, float64(v))
				}
				if frame[0]&0xC2 == 0 {
					inactive = append(inactive, [2]int{start, len(got)})
				}
			}
			if len(got) != len(want) {
				t.Fatalf("decoded %d samples, reference has %d", len(got), len(want))
			}
			corr := correlation(got, want)
			var g, w float64
			for _, s := range inactive {
				for i := s[0]; i < s[1]; i++ {
					g += got[i] * got[i]
					w += want[i] * want[i]
				}
			}
			t.Logf("correlation %.4f; %d of %d frames inactive, energy %.5f vs reference %.5f", corr, len(inactive), len(frames), math.Sqrt(g), math.Sqrt(w))
			if corr < c.minCorr {
				t.Errorf("correlation %.4f < %.2f", corr, c.minCorr)
			}
			if w > 0.01 && (g < w*0.25 || g > w*4) {
				t.Errorf("inactive frames decoded to energy %.5f, reference %.5f", math.Sqrt(g), math.Sqrt(w))
			}
		})
	}
}

func correlation(a, b []float64) float64 {
	var ma, mb float64
	for i := range a {
		ma += a[i]
		mb += b[i]
	}
	ma /= float64(len(a))
	mb /= float64(len(b))
	var ab, aa, bb float64
	for i := range a {
		ab += (a[i] - ma) * (b[i] - mb)
		aa += (a[i] - ma) * (a[i] - ma)
		bb += (b[i] - mb) * (b[i] - mb)
	}
	return ab / math.Sqrt(aa*bb)
}
