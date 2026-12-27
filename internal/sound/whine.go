package sound

import "math"

// Whine measures support for a previously identified jet tone. Sample
// the whitened spectrum at 0.2 Hz intervals instead of rounding shifts
// and pitches to logarithmic bins. Search ±3 Hz in emitted pitch and
// smooth over ±1 Hz with a parabolic window for the one-second FFT.
// The result is only comparable between fits of the same tone.
func (s *Spectrogram) Whine(heard []Heard, weight []float32, pitch float64) float32 {
	var sums [41]float32
	var norm float32
	for j, h := range heard {
		w := weight[j]
		if w == 0 {
			continue
		}
		norm += w * w
		row := s.Frames[j]
		for k := range sums {
			bin := (pitch + float64(k-20)*.2) * h.Shift / BinWidth
			i := int(bin)
			if i < 0 || i+1 >= len(row) {
				return 0
			}
			d := float32(bin - float64(i))
			sums[k] += w * ((1-d)*row[i] + d*row[i+1])
		}
	}
	if norm == 0 {
		return 0
	}
	var top float32
	for k := 5; k < len(sums)-5; k++ {
		var v float32
		for m := -5; m <= 5; m++ {
			v += sums[k+m] * float32(36-m*m)
		}
		top = max(v, top)
	}
	return top / float32(math.Sqrt(float64(norm)))
}
