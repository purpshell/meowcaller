package mlow

import (
	"math"
	"math/rand"
	"testing"
)

// perfSignal is a deterministic mix of two tones and noise, frame f.
func perfSignal(f int, rng *rand.Rand) []float32 {
	pcm := make([]float32, 960)
	for i := range pcm {
		t := float64(f*960+i) / 16000.0
		pcm[i] = float32(0.3*math.Sin(2*math.Pi*220*t) + 0.2*math.Sin(2*math.Pi*1375*t) + 0.05*(rng.Float64()*2-1))
	}
	return pcm
}

func BenchmarkMlowEncode(b *testing.B) {
	rng := rand.New(rand.NewSource(1))
	frames := make([][]float32, 50)
	for i := range frames {
		frames[i] = perfSignal(i, rng)
	}
	enc := NewMlowEncoder()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := enc.Encode(frames[i%len(frames)]); err != nil {
			b.Fatal(err)
		}
	}
}

// fftRecUncached is fftRec as it was before the twiddle cache.
func fftRecUncached(x []cpx, stride, n int, sign float32, out []cpx) {
	if n == 1 {
		out[0] = x[0]
		return
	}
	p := smallestFactor(n)
	if p == n {
		for k := 0; k < n; k++ {
			var acc cpx
			angK := sign * 2.0 * smplPI * float32(k) / float32(n)
			for j := 0; j < n; j++ {
				ang := angK * float32(j)
				w := cpx{re: float32(math.Cos(float64(ang))), im: float32(math.Sin(float64(ang)))}
				acc = acc.add(x[j*stride].mul(w))
			}
			out[k] = acc
		}
		return
	}
	m := n / p
	sub := make([]cpx, n)
	for q := 0; q < p; q++ {
		fftRecUncached(x[q*stride:], stride*p, m, sign, sub[q*m:(q+1)*m])
	}
	for k := 0; k < n; k++ {
		kmod := k % m
		var acc cpx
		for q := 0; q < p; q++ {
			ang := sign * 2.0 * smplPI * float32(k) * float32(q) / float32(n)
			tw := cpx{re: float32(math.Cos(float64(ang))), im: float32(math.Sin(float64(ang)))}
			acc = acc.add(sub[q*m+kmod].mul(tw))
		}
		out[k] = acc
	}
}

// TestCachedFFTIsBitIdentical runs fftRec and the uncached version over the
// lengths MLow uses plus prime and mixed-radix ones, in both directions.
func TestCachedFFTIsBitIdentical(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for _, n := range []int{2, 3, 5, 7, 12, 15, 25, 35, 49, 55, 60, 77, 120, 121, 125, 143, 169, 240, 256, 480, 512, 575, 576} {
		for _, sign := range []float32{-1, 1} {
			in := make([]cpx, n)
			for i := range in {
				in[i] = cpx{re: float32(rng.NormFloat64()), im: float32(rng.NormFloat64())}
			}
			got, want := make([]cpx, n), make([]cpx, n)
			fftRec(in, 1, n, sign, got)
			fftRecUncached(in, 1, n, sign, want)
			for i := range got {
				if math.Float32bits(got[i].re) != math.Float32bits(want[i].re) ||
					math.Float32bits(got[i].im) != math.Float32bits(want[i].im) {
					t.Fatalf("n=%d sign=%v bin %d: %v, want %v", n, sign, i, got[i], want[i])
				}
			}
		}
	}
}

func TestCachedDctTablesMatchABuild(t *testing.T) {
	if *lpcDctTables() != buildDctTables() {
		t.Fatal("cached LPC DCT tables differ from a fresh build")
	}
}
