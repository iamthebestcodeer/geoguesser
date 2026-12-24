package sound

import (
	"math"
	"testing"
)

func TestReduceMatchesDirectFilter(t *testing.T) {
	for _, rate := range []int{8000, 44100, 48000, 47999} {
		in := make([]float32, rate)
		for i := range in {
			in[i] = float32(math.Sin(float64(i) * 0.13))
		}
		want := directReduce(in, rate)
		for i, v := range reduce(in, rate) {
			if v != want[i] {
				t.Fatalf("rate %d sample %d got %g want %g", rate, i, v, want[i])
			}
		}
	}
}

func directReduce(in []float32, rate int) []float64 {
	ratio := float64(rate) / lowRate
	n := int(float64(len(in)) / ratio)
	out := make([]float64, n)
	const lobes = 12
	half := int(lobes * ratio)
	const cutoff = 0.9
	parallel(n, func(i int) {
		c := float64(i) * ratio
		k0 := int(c)
		var sum, norm float64
		for k := max(0, k0-half); k <= min(len(in)-1, k0+half); k++ {
			d := (float64(k) - c) / ratio
			w := 0.5 + 0.5*math.Cos(math.Pi*d/(lobes+1))
			if z := math.Pi * d * cutoff; z != 0 {
				w *= math.Sin(z) / z
			}
			sum += w * float64(in[k])
			norm += w
		}
		out[i] = sum / norm
	})
	return out
}
func TestShortAnalysis(t *testing.T) {
	if len(Analyze(Clip{Samples: make([]float32, lowRate-1), Rate: lowRate}).Frames) != 0 {
		t.Fatal("incomplete window")
	}
}
