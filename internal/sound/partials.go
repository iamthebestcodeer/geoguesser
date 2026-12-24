package sound

import "math"

// Partials measures the strongest lines and, separately, the upper
// harmonics left out of Hum. Restrict both to an already detected note.
type Partials struct {
	rows [][][2]float32
}

const partialMargin = 250

func (s *Spectrogram) Partials(hz float64) Partials {
	p := Partials{make([][][2]float32, len(s.Frames))}
	parallel(len(s.Frames), func(i int) {
		row := s.Frames[i]
		out := make([][2]float32, 2*partialMargin+1)
		for j := range out {
			bin := hz * math.Exp(float64(j-partialMargin)*LogStep) / BinWidth
			for h := 1; h <= 16; h++ {
				x := bin * float64(h)
				k := int(x)
				if k+1 >= len(row) {
					break
				}
				d := float32(x - float64(k))
				v := row[k]*(1-d) + row[k+1]*d
				out[j][0] += max(0, v) * max(0, v)
				if h > len(Hum.harmonics) {
					out[j][1] += v
				}
			}
		}
		p.rows[i] = out
	})
	return p
}

// Fit uses the same pitch throughout the pass, allowing three percent
// either way. Give faint approach and departure frames equal say on
// upper harmonics, where a small Doppler change moves the line most.
func (p Partials) Fit(h []Heard, w []float32) [2]float64 {
	const radius = 15
	var sums [2][2*radius + 1]float32
	var norm float64
	for i, a := range w {
		if a == 0 {
			continue
		}
		off := math.Log(h[i].Shift)/LogStep + partialMargin - radius
		k := int(off)
		row := p.rows[i]
		if off < 0 || k+len(sums[0]) >= len(row) {
			return [2]float64{}
		}
		norm += float64(a * a)
		d := float32(off - float64(k))
		for j := range sums[0] {
			u, v := row[k+j], row[k+j+1]
			sums[0][j] += a * (u[0]*(1-d) + v[0]*d)
			sums[1][j] += u[1]*(1-d) + v[1]*d
		}
	}
	if norm == 0 {
		return [2]float64{}
	}
	var best [2]float64
	for i, row := range sums {
		for _, v := range row {
			best[i] = max(best[i], float64(v))
		}
	}
	best[0] /= math.Sqrt(norm)
	return best
}
