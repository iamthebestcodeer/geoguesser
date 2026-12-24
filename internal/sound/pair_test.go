package sound

import (
	"math/rand/v2"
	"reflect"
	"testing"
)

func TestRidgePair(t *testing.T) {
	s := Spectrogram{Start: 123}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 9 {
		row := make([]float32, numBins)
		for i := range row {
			row[i] = rng.Float32()*5 - 1
		}
		s.Frames = append(s.Frames, row)
	}
	for _, band := range []*Band{Hum, Tone} {
		for _, blur := range []int{0, 4} {
			fine, coarse := s.RidgePair(band, blur)
			if !reflect.DeepEqual(fine, s.Ridge(band, 0)) || !reflect.DeepEqual(coarse, s.Ridge(band, blur).Thin()) {
				t.Fatalf("shared folding changed scores for %v, blur %d", band, blur)
			}
		}
	}
}
