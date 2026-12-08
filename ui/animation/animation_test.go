package animation

import (
	"math"
	"testing"
)

const epsilon = 1e-9

func closeTo(got, want float64) bool {
	return math.Abs(got-want) <= epsilon
}

func TestEasingEndpoints(t *testing.T) {
	easings := map[string]EasingFunc{
		"Linear":         Linear,
		"EaseInQuad":     EaseInQuad,
		"EaseOutQuad":    EaseOutQuad,
		"EaseInOutCubic": EaseInOutCubic,
	}
	for name, ease := range easings {
		t.Run(name, func(t *testing.T) {
			if got := ease(0); !closeTo(got, 0) {
				t.Errorf("%s(0) = %v, want 0", name, got)
			}
			if got := ease(1); !closeTo(got, 1) {
				t.Errorf("%s(1) = %v, want 1", name, got)
			}
		})
	}
}

func TestEasingMidpoints(t *testing.T) {
	tests := []struct {
		name string
		ease EasingFunc
		want float64
	}{
		{"Linear", Linear, 0.5},
		{"EaseInQuad", EaseInQuad, 0.25},
		{"EaseOutQuad", EaseOutQuad, 0.75},
		{"EaseInOutCubic", EaseInOutCubic, 0.5},
	}
	for _, tc := range tests {
		if got := tc.ease(0.5); !closeTo(got, tc.want) {
			t.Errorf("%s(0.5) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEaseInOutCubicIsSymmetric(t *testing.T) {
	for _, ti := range []float64{0.1, 0.25, 0.4, 0.5, 0.6, 0.75, 0.9} {
		got := EaseInOutCubic(ti) + EaseInOutCubic(1-ti)
		if !closeTo(got, 1) {
			t.Errorf("EaseInOutCubic(%v)+EaseInOutCubic(%v) = %v, want 1", ti, 1-ti, got)
		}
	}
}

func TestEasingsAreMonotonic(t *testing.T) {
	easings := []struct {
		name string
		ease EasingFunc
	}{
		{"Linear", Linear},
		{"EaseInQuad", EaseInQuad},
		{"EaseOutQuad", EaseOutQuad},
		{"EaseInOutCubic", EaseInOutCubic},
	}
	for _, tc := range easings {
		t.Run(tc.name, func(t *testing.T) {
			prev := tc.ease(0)
			for i := 1; i <= 1000; i++ {
				ti := float64(i) / 1000
				got := tc.ease(ti)
				if got < prev-epsilon {
					t.Fatalf("%s is not monotonic at t=%v: %v < %v", tc.name, ti, got, prev)
				}
				prev = got
			}
		})
	}
}

func TestEasingDeterministic(t *testing.T) {
	for _, ti := range []float64{0, 0.123456789, 0.5, 0.999999, 1} {
		first := EaseInOutCubic(ti)
		for i := 0; i < 10; i++ {
			if got := EaseInOutCubic(ti); got != first {
				t.Fatalf("EaseInOutCubic(%v) not deterministic: %v != %v", ti, got, first)
			}
		}
	}
}

func TestSpringStartsAtZero(t *testing.T) {
	for _, damping := range []float64{0.5, 1, 10} {
		for _, freq := range []float64{0, 1, 6.283185307179586} {
			if got := Spring(0, damping, freq); !closeTo(got, 0) {
				t.Errorf("Spring(0, %v, %v) = %v, want 0", damping, freq, got)
			}
		}
	}
}

func TestSpringConvergesToRest(t *testing.T) {
	// A positive damping term makes the exponential factor vanish quickly.
	got := Spring(100, 10, 6.283185307179586)
	if math.Abs(got-1) > 1e-6 {
		t.Errorf("Spring(100, 10, 2pi) = %v, want ~1", got)
	}
}

func TestSpringWithZeroDampingAndZeroFrequencyIsZero(t *testing.T) {
	// 1 - exp(0)*cos(0) == 0 for every t: a useful degenerate-input invariant.
	for _, ti := range []float64{-2, 0, 0.5, 1, 7} {
		if got := Spring(ti, 0, 0); !closeTo(got, 0) {
			t.Errorf("Spring(%v, 0, 0) = %v, want 0", ti, got)
		}
	}
}

func TestSpringNegativeTimeStaysFiniteAndDeterministic(t *testing.T) {
	got := Spring(-1, 1, 1)
	if math.IsNaN(got) || math.IsInf(got, 0) {
		t.Fatalf("Spring(-1,1,1) = %v, want finite", got)
	}
	if again := Spring(-1, 1, 1); again != got {
		t.Fatalf("Spring not deterministic: %v != %v", again, got)
	}
}

func TestInterpolateLinearDefaults(t *testing.T) {
	if got := Interpolate(10, 20, 0, nil); !closeTo(got, 10) {
		t.Errorf("Interpolate start = %v, want 10", got)
	}
	if got := Interpolate(10, 20, 0.5, nil); !closeTo(got, 15) {
		t.Errorf("Interpolate midpoint = %v, want 15", got)
	}
	if got := Interpolate(10, 20, 1, nil); !closeTo(got, 20) {
		t.Errorf("Interpolate end = %v, want 20", got)
	}
}

func TestInterpolateUsesProvidedEasing(t *testing.T) {
	if got := Interpolate(0, 100, 0.5, EaseInQuad); !closeTo(got, 25) {
		t.Errorf("Interpolate with EaseInQuad at 0.5 = %v, want 25", got)
	}
}

func TestInterpolateZeroSpan(t *testing.T) {
	for _, ti := range []float64{0, 0.25, 1} {
		if got := Interpolate(42, 42, ti, EaseInOutCubic); !closeTo(got, 42) {
			t.Errorf("zero-span Interpolate at %v = %v, want 42", ti, got)
		}
	}
}

func TestInterpolateZeroAndNegativeProgress(t *testing.T) {
	// No easing means linear extrapolation; zero progress always returns start.
	if got := Interpolate(5, 9, 0, nil); got != 5 {
		t.Errorf("Interpolate at 0 = %v, want 5", got)
	}
	if got := Interpolate(5, 9, -1, nil); got != 1 {
		t.Errorf("Interpolate at -1 = %v, want 1", got)
	}
	if got := Interpolate(5, 9, 2, nil); got != 13 {
		t.Errorf("Interpolate at 2 = %v, want 13", got)
	}
}

func TestInterpolateNegativeSpan(t *testing.T) {
	if got := Interpolate(100, 0, 0.5, nil); !closeTo(got, 50) {
		t.Errorf("Interpolate reversed span = %v, want 50", got)
	}
}
