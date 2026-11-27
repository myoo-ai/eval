// Package stats holds the small, deterministic statistics behind eval
// reports. It covers Wilson intervals for rates, bootstrap intervals for
// paired deltas, the minimum detectable effect and the verdict rule.
package stats

import "math"

// Interval is a two-sided confidence interval.
type Interval struct {
	Lo float64 `json:"lo"`
	Hi float64 `json:"hi"`
}

// Mean returns the arithmetic mean, 0 for no values.
func Mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

// SD returns the sample standard deviation (n-1 denominator), 0 for fewer
// than 2 values.
func SD(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	m := Mean(xs)
	var ss float64
	for _, x := range xs {
		ss += (x - m) * (x - m)
	}
	return math.Sqrt(ss / float64(len(xs)-1))
}

// Z returns the two-sided standard normal quantile for a confidence level
// such as 0.95, which gives 1.96.
func Z(level float64) float64 {
	return math.Sqrt2 * math.Erfinv(level)
}

// Wilson returns the Wilson score interval of successes out of n at the
// given confidence level. With n = 0 it returns [0, 1].
func Wilson(successes, n int, level float64) Interval {
	if n <= 0 {
		return Interval{Lo: 0, Hi: 1}
	}
	z := Z(level)
	nf := float64(n)
	p := float64(successes) / nf
	z2 := z * z
	denom := 1 + z2/nf
	center := (p + z2/(2*nf)) / denom
	half := z * math.Sqrt(p*(1-p)/nf+z2/(4*nf*nf)) / denom
	return Interval{Lo: math.Max(0, center-half), Hi: math.Min(1, center+half)}
}

// MDE returns the minimum detectable effect of a paired design with n
// pairs whose differences have standard deviation sd, at a two-sided
// alpha of 0.05 and 80% power. It is +Inf for n < 1.
func MDE(sd float64, n int) float64 {
	if n < 1 {
		return math.Inf(1)
	}
	return (1.96 + 0.84) * sd / math.Sqrt(float64(n))
}
