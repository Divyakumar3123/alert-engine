package rule

import (
	"math"
	"testing"
)

func TestKnownAcceptsOnlyFiniteNumbers(t *testing.T) {
	for _, v := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		if got := Known(v); got != (Value{}) {
			t.Errorf("Known(%v) = %+v, want an empty value", v, got)
		}
	}
	for _, v := range []float64{0, -1, math.MaxFloat64} {
		if got := Known(v); !got.OK || got.V != v {
			t.Errorf("Known(%v) = %+v, want the original number", v, got)
		}
	}
}
