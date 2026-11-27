package stats

import (
	"math"
	"math/rand/v2"
	"slices"
)

// DefaultResamples is the bootstrap resample count used when a caller
// passes 0.
const DefaultResamples = 10000

// Bootstrap holds the sorted means of bootstrap resamples, so several
// confidence levels can be read from one resampling pass.
type Bootstrap struct {
	means []float64
}

// Resample draws resamples (DefaultResamples when <= 0) samples of len(xs)
// values with replacement from xs, using a PCG generator seeded with seed.
// The same input and seed always give the same result.
func Resample(xs []float64, resamples int, seed uint64) Bootstrap {
	if len(xs) == 0 {
		return Bootstrap{}
	}
	if resamples <= 0 {
		resamples = DefaultResamples
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	means := make([]float64, resamples)
	n := len(xs)
	for i := range means {
		var sum float64
		for range n {
			sum += xs[rng.IntN(n)]
		}
		means[i] = sum / float64(n)
	}
	slices.Sort(means)
	return Bootstrap{means: means}
}

// CI returns the percentile interval of the resampled means at the given
// confidence level. It is the zero Interval when there was nothing to
// resample.
func (b Bootstrap) CI(level float64) Interval {
	n := len(b.means)
	if n == 0 {
		return Interval{}
	}
	alpha := (1 - level) / 2
	lo := int(math.Floor(alpha * float64(n)))
	hi := int(math.Ceil((1-alpha)*float64(n))) - 1
	lo = min(max(lo, 0), n-1)
	hi = min(max(hi, lo), n-1)
	return Interval{Lo: b.means[lo], Hi: b.means[hi]}
}

// BootstrapCI is Resample followed by CI for a single level.
func BootstrapCI(xs []float64, level float64, resamples int, seed uint64) Interval {
	return Resample(xs, resamples, seed).CI(level)
}
