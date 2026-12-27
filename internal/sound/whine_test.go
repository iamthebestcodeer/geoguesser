package sound

import (
	"math"
	"testing"
)

func TestWhineFollowsChangingPitch(t *testing.T) {
	const pitch = 348.7
	var spec Spectrogram
	var heard, reversed []Heard
	var weights []float32
	for i := -5; i <= 5; i++ {
		shift := 1 - float64(i)*.03
		row := make([]float32, numBins)
		for j := range row {
			offset := float64(j)*BinWidth - pitch*shift
			row[j] = float32(math.Exp(-offset * offset))
		}
		spec.Frames = append(spec.Frames, row)
		heard = append(heard, Heard{Shift: shift})
		reversed = append(reversed, Heard{Shift: 2 - shift})
		weights = append(weights, 1)
	}
	// A coarse guess can be a few bins away. A single crossing of
	// the tone should contribute far less than following the full sweep.
	score := spec.Whine(heard, weights, pitch+1.7)
	if score <= 0 || score < 5*spec.Whine(reversed, weights, pitch+1.7) {
		t.Fatalf("weak sweep score %g", score)
	}
	clear(weights)
	if got := spec.Whine(heard, weights, pitch); got != 0 {
		t.Fatalf("silent score %g", got)
	}
}
