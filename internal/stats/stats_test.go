package stats

import (
	"math"
	"testing"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestMeanSD(t *testing.T) {
	tests := []struct {
		name     string
		xs       []float64
		mean, sd float64
	}{
		{"empty", nil, 0, 0},
		{"single", []float64{3}, 3, 0},
		{"textbook", []float64{2, 4, 4, 4, 5, 5, 7, 9}, 5, math.Sqrt(32.0 / 7)},
		{"deltas", []float64{-1, 0, 1}, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Mean(tt.xs); !near(got, tt.mean, 1e-12) {
				t.Errorf("Mean(%v) = %v, want %v", tt.xs, got, tt.mean)
			}
			if got := SD(tt.xs); !near(got, tt.sd, 1e-12) {
				t.Errorf("SD(%v) = %v, want %v", tt.xs, got, tt.sd)
			}
		})
	}
}

func TestZ(t *testing.T) {
	tests := []struct{ level, want float64 }{
		{0.95, 1.959964},
		{0.90, 1.644854},
		{0.99, 2.575829},
	}
	for _, tt := range tests {
		if got := Z(tt.level); !near(got, tt.want, 1e-5) {
			t.Errorf("Z(%v) = %v, want %v", tt.level, got, tt.want)
		}
	}
}

func TestWilson(t *testing.T) {
	tests := []struct {
		name   string
		k, n   int
		level  float64
		lo, hi float64
	}{
		{"none", 0, 0, 0.95, 0, 1},
		{"zero of ten", 0, 10, 0.95, 0, 0.2775},
		{"half of ten", 5, 10, 0.95, 0.2366, 0.7634},
		{"eight of ten", 8, 10, 0.95, 0.4902, 0.9433},
		{"three of three", 3, 3, 0.95, 0.4385, 1},
		{"one of twenty at 90", 1, 20, 0.90, 0.0112, 0.1960},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Wilson(tt.k, tt.n, tt.level)
			if !near(got.Lo, tt.lo, 5e-4) || !near(got.Hi, tt.hi, 5e-4) {
				t.Errorf("Wilson(%d, %d, %v) = %+v, want [%v, %v]", tt.k, tt.n, tt.level, got, tt.lo, tt.hi)
			}
		})
	}
}

func TestMDE(t *testing.T) {
	tests := []struct {
		sd   float64
		n    int
		want float64
	}{
		{0.5, 49, 0.2},
		{0.3, 9, 0.28},
		{0, 10, 0},
		{0.4, 0, math.Inf(1)},
	}
	for _, tt := range tests {
		if got := MDE(tt.sd, tt.n); !near(got, tt.want, 1e-12) && got != tt.want {
			t.Errorf("MDE(%v, %d) = %v, want %v", tt.sd, tt.n, got, tt.want)
		}
	}
}

func TestBootstrap(t *testing.T) {
	alternating := make([]float64, 100)
	for i := range alternating {
		alternating[i] = float64(i % 2)
	}
	tests := []struct {
		name   string
		xs     []float64
		level  float64
		lo, hi float64
		tol    float64
	}{
		{"empty", nil, 0.95, 0, 0, 0},
		{"constant", []float64{0.4, 0.4, 0.4}, 0.95, 0.4, 0.4, 1e-12},
		{"alternating 95", alternating, 0.95, 0.402, 0.598, 0.015},
		{"alternating 90", alternating, 0.90, 0.418, 0.582, 0.015},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BootstrapCI(tt.xs, tt.level, 0, 1)
			if !near(got.Lo, tt.lo, tt.tol) || !near(got.Hi, tt.hi, tt.tol) {
				t.Errorf("BootstrapCI(%s, %v) = %+v, want about [%v, %v]", tt.name, tt.level, got, tt.lo, tt.hi)
			}
		})
	}
}

func TestBootstrapDeterministic(t *testing.T) {
	xs := []float64{-0.5, 0, 0.25, 0.5, 1, 1, -1, 0.75}
	a := Resample(xs, 2000, 42)
	b := Resample(xs, 2000, 42)
	if a.CI(0.95) != b.CI(0.95) {
		t.Errorf("same seed gave %+v and %+v", a.CI(0.95), b.CI(0.95))
	}
	ci95, ci90 := a.CI(0.95), a.CI(0.90)
	if ci90.Lo < ci95.Lo || ci90.Hi > ci95.Hi {
		t.Errorf("90%% interval %+v is not inside 95%% interval %+v", ci90, ci95)
	}
	m := Mean(xs)
	if m < ci90.Lo || m > ci90.Hi {
		t.Errorf("mean %v outside 90%% interval %+v", m, ci90)
	}
}

func TestVerdict(t *testing.T) {
	tests := []struct {
		name                   string
		lo95, hi95, lo90, hi90 float64
		margin                 float64
		want                   string
	}{
		{"helps", 0.01, 0.4, 0.05, 0.35, 0.1, Helps},
		{"hurts", -0.4, -0.01, -0.35, -0.05, 0.1, Hurts},
		{"equivalent", -0.12, 0.11, -0.08, 0.09, 0.1, Equivalent},
		{"wide", -0.3, 0.3, -0.25, 0.25, 0.1, Inconclusive},
		{"touches zero", 0, 0.4, 0.02, 0.3, 0.1, Inconclusive},
		{"on the margin", -0.1, 0.05, -0.1, 0.04, 0.1, Inconclusive},
		{"no margin", -0.01, 0.01, -0.005, 0.005, 0, Inconclusive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Verdict(tt.lo95, tt.hi95, tt.lo90, tt.hi90, tt.margin); got != tt.want {
				t.Errorf("Verdict(%v, %v, %v, %v, %v) = %q, want %q", tt.lo95, tt.hi95, tt.lo90, tt.hi90, tt.margin, got, tt.want)
			}
		})
	}
}
