package sound

import "testing"

func TestUpperHarmonicDoppler(t *testing.T) {
	// A lone sixth harmonic switches from approach to departure.
	// No single pitch at a stationary observer should explain both halves.
	s := Spectrogram{}
	var heard, flat []Heard
	var weights []float32
	for i := range 20 {
		shift := 1.1
		if i >= 10 {
			shift = .9
		}
		row := make([]float32, numBins)
		k := int(6 * 100 * shift / BinWidth)
		for j := k - 3; j <= k+3; j++ {
			row[j] = 4
		}
		s.Frames = append(s.Frames, row)
		heard = append(heard, Heard{Shift: shift})
		flat = append(flat, Heard{Shift: 1})
		weights = append(weights, 1)
	}
	p := s.Partials(100)
	moving, fixed := p.Fit(heard, weights), p.Fit(flat, weights)
	for i, v := range moving {
		if v <= fixed[i] {
			t.Fatalf("moving %v vs stationary %v", moving, fixed)
		}
	}
	clear(weights)
	if got := p.Fit(heard, weights); got != [2]float64{} {
		t.Fatalf("silent fit %v", got)
	}
}
