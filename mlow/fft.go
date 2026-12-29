package mlow

import (
	"math"
	"sync"
)

// cpx is a single-precision complex value.
//
// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/674e85164b35ca19115dfebcf605708d15951ee7/wacore/src/voip/mlow/smpl_perc.rs#L318-L343
type cpx struct {
	re, im float32
}

func (a cpx) add(b cpx) cpx {
	return cpx{re: a.re + b.re, im: a.im + b.im}
}

func (a cpx) mul(b cpx) cpx {
	return cpx{
		re: a.re*b.re - a.im*b.im,
		im: a.re*b.im + a.im*b.re,
	}
}

// mulPinned pins arm64 FMA fusion to the pattern fftRecUncached compiles to:
// rounded a.re*b.re then fused a.im*b.im, and rounded a.im*b.re then fused
// a.re*b.im. The float32 conversions are rounding barriers.
func (a cpx) mulPinned(b cpx) cpx {
	return cpx{
		re: float32(a.re*b.re) - a.im*b.im,
		im: float32(a.im*b.re) + a.re*b.im,
	}
}

// smallestFactor returns the smallest prime factor of n (>= 2).
func smallestFactor(n int) int {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/674e85164b35ca19115dfebcf605708d15951ee7/wacore/src/voip/mlow/smpl_perc.rs#L346-L358
	if n%2 == 0 {
		return 2
	}
	p := 3
	for p*p <= n {
		if n%p == 0 {
			return p
		}
		p += 2
	}
	return n
}

// fftPlan caches the factorization tree and twiddle tables for one (n, sign)
// transform so hot-path FFT calls do zero sync.Map lookups, zero integer
// factorizations, and zero heap allocations.
type fftPlan struct {
	n, p, m int
	sign    float32
	tw      []cpx    // p==2: w[k*2+1] (len n); p==3: q=1 then q=2 (len 2*n); else full n*cols table
	child   *fftPlan // nil for n==1 or prime n
}

type fftPlanKey struct {
	n    int
	sign float32
}

var (
	fftPlanCache sync.Map // fftPlanKey -> *fftPlan

	// Prebuilt plans for the exact lengths MLow uses on the audio hot path.
	fftPlan512Fwd = buildFFTPlan(512, -1.0)
	fftPlan576Fwd = buildFFTPlan(576, -1.0)
	fftPlan576Inv = buildFFTPlan(576, 1.0)
)

func getFFTPlan(n int, sign float32) *fftPlan {
	switch n {
	case 512:
		if sign == -1.0 {
			return fftPlan512Fwd
		}
	case 576:
		if sign == -1.0 {
			return fftPlan576Fwd
		}
		if sign == 1.0 {
			return fftPlan576Inv
		}
	}
	key := fftPlanKey{n: n, sign: sign}
	if v, ok := fftPlanCache.Load(key); ok {
		return v.(*fftPlan)
	}
	p := buildFFTPlan(n, sign)
	v, _ := fftPlanCache.LoadOrStore(key, p)
	return v.(*fftPlan)
}

func buildFFTPlan(n int, sign float32) *fftPlan {
	if n <= 1 {
		return &fftPlan{n: n, sign: sign}
	}
	p := smallestFactor(n)
	if p == n {
		return &fftPlan{
			n:    n,
			p:    p,
			sign: sign,
			tw:   twiddles(n, n, sign),
		}
	}
	m := n / p
	full := twiddles(n, p, sign)
	var tw []cpx
	switch p {
	case 2:
		// q=0 is always {1, 0}; pack only q=1 contiguously for unit-stride loads.
		tw = make([]cpx, n)
		for k := 0; k < n; k++ {
			tw[k] = full[k*2+1]
		}
	case 3:
		// q=0 is always {1, 0}; pack q=1 into tw[:n] and q=2 into tw[n:].
		tw = make([]cpx, 2*n)
		for k := 0; k < n; k++ {
			tw[k] = full[k*3+1]
			tw[n+k] = full[k*3+2]
		}
	default:
		tw = full
	}
	return &fftPlan{
		n:     n,
		p:     p,
		m:     m,
		sign:  sign,
		tw:    tw,
		child: buildFFTPlan(m, sign),
	}
}

// fftExec runs the recursive mixed-radix Cooley-Tukey DFT using a precomputed
// plan and caller-provided scratch space (len >= 2*plan.n).
// Arithmetic order matches fftRecUncached bit-for-bit.
func fftExec(x []cpx, stride int, plan *fftPlan, out, scratch []cpx) {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/674e85164b35ca19115dfebcf605708d15951ee7/wacore/src/voip/mlow/smpl_perc.rs#L362-L405
	n := plan.n
	if n == 1 {
		out[0] = x[0]
		return
	}
	p := plan.p
	if n == 2 {
		x0 := x[0]
		x1 := x[stride]
		w := plan.tw
		_ = w[3]
		t0 := w[1]
		t1 := w[3]
		_ = out[1]
		out[0] = x0.add(x1.mulPinned(t0))
		out[1] = x0.add(x1.mulPinned(t1))
		return
	}
	if p == n {
		w := plan.tw
		if n == 3 {
			x0 := x[0]
			x1 := x[stride]
			x2 := x[2*stride]
			_ = w[8]
			_ = out[2]
			out[0] = x0.add(x1.mulPinned(w[1])).add(x2.mulPinned(w[2]))
			out[1] = x0.add(x1.mulPinned(w[4])).add(x2.mulPinned(w[5]))
			out[2] = x0.add(x1.mulPinned(w[7])).add(x2.mulPinned(w[8]))
			return
		}
		_ = out[n-1]
		for k := 0; k < n; k++ {
			var acc cpx
			row := w[k*n : (k+1)*n]
			_ = row[n-1]
			for j := 0; j < n; j++ {
				acc = acc.add(x[j*stride].mulPinned(row[j]))
			}
			out[k] = acc
		}
		return
	}

	m := plan.m
	sub := scratch[:n]
	nextScratch := scratch[n:]
	child := plan.child
	if p == 2 {
		fftExec(x, stride*2, child, sub[:m], nextScratch)
		fftExec(x[stride:], stride*2, child, sub[m:n], nextScratch)
		s0 := sub[:m]
		s1 := sub[m:n]
		tw0 := plan.tw[:m]
		tw1 := plan.tw[m:n]
		out0 := out[:m]
		out1 := out[m:n]
		_ = s0[m-1]
		_ = s1[m-1]
		_ = tw0[m-1]
		_ = tw1[m-1]
		_ = out0[m-1]
		_ = out1[m-1]
		for k := 0; k < m; k++ {
			a := s0[k]
			b := s1[k]
			t0 := tw0[k]
			t1 := tw1[k]
			out0[k] = a.add(b.mulPinned(t0))
			out1[k] = a.add(b.mulPinned(t1))
		}
		return
	}
	if p == 3 {
		m2 := 2 * m
		fftExec(x, stride*3, child, sub[:m], nextScratch)
		fftExec(x[stride:], stride*3, child, sub[m:m2], nextScratch)
		fftExec(x[2*stride:], stride*3, child, sub[m2:n], nextScratch)
		s0 := sub[:m]
		s1 := sub[m:m2]
		s2 := sub[m2:n]
		tw1 := plan.tw[:n]
		tw2 := plan.tw[n:]
		_ = s0[m-1]
		_ = s1[m-1]
		_ = s2[m-1]
		_ = tw1[n-1]
		_ = tw2[n-1]
		_ = out[n-1]
		for k := 0; k < m; k++ {
			a := s0[k]
			b := s1[k]
			c := s2[k]
			k1 := k + m
			k2 := k + m2
			out[k] = a.add(b.mulPinned(tw1[k])).add(c.mulPinned(tw2[k]))
			out[k1] = a.add(b.mulPinned(tw1[k1])).add(c.mulPinned(tw2[k1]))
			out[k2] = a.add(b.mulPinned(tw1[k2])).add(c.mulPinned(tw2[k2]))
		}
		return
	}

	for q := 0; q < p; q++ {
		fftExec(x[q*stride:], stride*p, child, sub[q*m:(q+1)*m], nextScratch)
	}
	w := plan.tw
	_ = out[n-1]
	for r := 0; r < p; r++ {
		base := r * m
		for kmod := 0; kmod < m; kmod++ {
			k := base + kmod
			var acc cpx
			row := w[k*p : (k+1)*p]
			_ = row[p-1]
			for q := 0; q < p; q++ {
				acc = acc.add(sub[q*m+kmod].mulPinned(row[q]))
			}
			out[k] = acc
		}
	}
}

// fftRec is the recursive mixed-radix Cooley-Tukey DFT. sign is -1 forward, +1
// inverse (unnormalized). x holds n inputs at the given stride; out is contiguous.
func fftRec(x []cpx, stride, n int, sign float32, out []cpx) {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/674e85164b35ca19115dfebcf605708d15951ee7/wacore/src/voip/mlow/smpl_perc.rs#L362-L405
	plan := getFFTPlan(n, sign)
	if n <= percwNfft {
		var scratch [2 * percwNfft]cpx
		fftExec(x, stride, plan, out, scratch[:2*n])
		return
	}
	scratch := make([]cpx, 2*n)
	fftExec(x, stride, plan, out, scratch)
}

// twiddleKey identifies one fftRec twiddle table.
type twiddleKey struct {
	n, cols int
	sign    float32
}

var twiddleCache sync.Map // twiddleKey -> []cpx

// twiddles returns the n x cols table of the twiddles fftRec uses at length n:
// cols == n for the prime-length DFT, cols == p for a radix-p combine. Each
// entry is computed with exactly the float32 expression fftRec used inline, so
// the cached values are bit-identical to the uncached ones.
func twiddles(n, cols int, sign float32) []cpx {
	key := twiddleKey{n: n, cols: cols, sign: sign}
	if v, ok := twiddleCache.Load(key); ok {
		return v.([]cpx)
	}
	t := make([]cpx, n*cols)
	for k := 0; k < n; k++ {
		if cols == n {
			angK := sign * 2.0 * smplPI * float32(k) / float32(n)
			for j := 0; j < n; j++ {
				ang := angK * float32(j)
				t[k*cols+j] = cpx{re: float32(math.Cos(float64(ang))), im: float32(math.Sin(float64(ang)))}
			}
			continue
		}
		for q := 0; q < cols; q++ {
			ang := sign * 2.0 * smplPI * float32(k) * float32(q) / float32(n)
			t[k*cols+q] = cpx{re: float32(math.Cos(float64(ang))), im: float32(math.Sin(float64(ang)))}
		}
	}
	v, _ := twiddleCache.LoadOrStore(key, t)
	return v.([]cpx)
}

// cfft computes the complex FFT of a mixed-radix length into out. sign=-1 forward,
// +1 inverse.
func cfft(input, out []cpx, sign float32) {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/674e85164b35ca19115dfebcf605708d15951ee7/wacore/src/voip/mlow/smpl_perc.rs#L408-L412
	fftRec(input, 1, len(input), sign, out)
}

// rfftForwardOrdered is the forward real FFT of n real samples, re-packed into the
// ordered REAL layout: f[0]=DC.re, f[1]=Nyquist.re, then [re,im] pairs for bins
// 1..n/2-1. Output length is n.
func rfftForwardOrdered(time, f []float32) {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/674e85164b35ca19115dfebcf605708d15951ee7/wacore/src/voip/mlow/smpl_perc.rs#L416-L432
	n := len(time)
	var cin, spec []cpx
	var cinBuf, specBuf [percwNfft]cpx
	var scratchBuf [2 * percwNfft]cpx
	var scratch []cpx
	if n <= percwNfft {
		cin = cinBuf[:n]
		spec = specBuf[:n]
		scratch = scratchBuf[:2*n]
	} else {
		cin = make([]cpx, n)
		spec = make([]cpx, n)
		scratch = make([]cpx, 2*n)
	}
	for i := 0; i < n; i++ {
		cin[i] = cpx{re: time[i]}
	}
	fftExec(cin, 1, getFFTPlan(n, -1.0), spec, scratch)
	f[0] = spec[0].re
	f[1] = spec[n/2].re
	for i := 1; i < n/2; i++ {
		f[2*i] = spec[i].re
		f[2*i+1] = spec[i].im
	}
}
