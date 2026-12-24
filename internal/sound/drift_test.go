package sound

import (
	"math"
	"testing"
)

func TestDriftGain(t *testing.T) {
	const n = 120
	const pitch = 100
	heard := make([]Heard, n)
	weight := make([]float32, n)
	r := Ridges{band: Hum, every: 1, Frames: make([][]float32, n)}
	for _, tc := range []struct {
		name      string
		even, odd int
		want      bool
	}{
		{"steady", 0, 0, false}, {"rising", 12, 12, true}, {"falling", -8, -8, true}, {"opposite directions", -12, 12, false}, {"only one half drifts", 0, 16, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range heard {
				heard[i] = Heard{Shift: 1, OK: true}
				weight[i] = 1
				slope := tc.even
				if i/10%2 == 1 {
					slope = tc.odd
				}
				k := pitch + int(Hum.margin/LogStep+.5) + int(math.Round(float64(slope)*(float64(i)/(n-1)-.5)))
				row := make([]float32, Hum.bins)
				row[k] = 3
				r.Frames[i] = row
			}
			if v := r.DriftGain(heard, weight, pitch); (v > 0) != tc.want {
				t.Fatalf("gain %g", v)
			}
			weight[n/2] = 0
			if v := r.DriftGain(heard, weight, pitch); v != 0 {
				t.Fatalf("incomplete track gained %g", v)
			}
		})
	}
}
