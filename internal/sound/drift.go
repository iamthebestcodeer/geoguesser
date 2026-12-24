package sound

import "math"

// DriftGain checks whether a steady RPM change predicts the sound better
// than a fixed pitch. Fit on alternating five-second blocks, scoring only
// the other blocks. Both halves must prefer the same direction and improve
// on their own held-out frames. Used only to diversify tied alternatives.
func (r *Ridges) DriftGain(heard []Heard, weight []float32, pitch int) float64 {
	const block = int(5 / FrameHop)
	const radius = 10 // 2% either side, up to 4% change across the clip
	n := len(weight)
	if r.every != 1 || n < 4*block {
		return 0
	}
	start := make([]int, n)
	var norm float64
	for i, w := range weight {
		if w == 0 {
			return 0
		}
		start[i] = int((math.Log(heard[i].Shift)+r.band.margin)/LogStep+.5) + pitch
		if start[i] < 2*radius || start[i]+2*radius >= len(r.Frames[i]) {
			return 0
		}
		norm += float64(w * w)
	}
	type fit struct {
		train, test float32
		slope       int
	}
	var fixed, changing [2]fit
	for slope := -2 * radius; slope <= 2*radius; slope++ {
		var sums [2][2*radius + 1]float32
		for i, w := range weight {
			k := start[i] + int(math.Round(float64(slope)*(float64(i)/float64(n-1)-.5))) - radius
			row := r.Frames[i][k : k+2*radius+1]
			part := &sums[i/block%2]
			for j, v := range row {
				part[j] += w * v
			}
		}
		for train := range 2 {
			for j, v := range sums[train] {
				candidate := fit{v, sums[1-train][j], slope}
				if slope == 0 && v > fixed[train].train {
					fixed[train] = candidate
				}
				if v > changing[train].train {
					changing[train] = candidate
				}
			}
		}
	}
	if changing[0].slope*changing[1].slope <= 0 {
		return 0
	}
	var gain float64
	for i, f := range changing {
		if f.test <= fixed[i].test {
			return 0
		}
		gain += float64(f.test - fixed[i].test)
	}
	return gain / math.Sqrt(norm)
}
