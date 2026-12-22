package solver

import (
	"slices"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// Fit is how well a flight explains a recording from a known spot.
type Fit struct {
	Name, Type string
	Score      float64
	Pitch      float64
	Shift      float64 // seconds the recording's clock was moved
	Near       float64 // metres
}

// Clock tries a recording from a known spot against every flight, jets too,
// with its start moved by up to reach seconds each way. It tells when a
// recording was made, or how far off its clock is. Best first.
func Clock(clip sound.Clip, tracks []flights.Track, at geo.LatLon, terrain *geo.Terrain, air AirAt, reach float64) []Fit {
	spec := sound.Analyze(clip)
	fine := spec.Ridge(0)
	s := &search{start: spec.Start, frames: len(spec.Frames), terrain: terrain}
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	var out []Fit
	for _, t := range tracks {
		best := Fit{Name: t.Name(), Type: t.Meta.Type}
		for _, p := range sound.Paths(t.Points) {
			fl := newFlight(t, p, clip, air)
			f := &fl
			for d := -reach; d <= reach; d += 0.5 {
				s.start = spec.Start + d
				if v, k, near := s.match(fine, f, at, &b); float64(v) > best.Score {
					best.Score, best.Pitch, best.Shift, best.Near = float64(v), sound.PitchHz(k), d, near
				}
			}
		}
		if best.Score > 0 {
			out = append(out, best)
		}
	}
	slices.SortFunc(out, func(a, b Fit) int { return cmp(b.Score, a.Score) })
	return out[:min(len(out), 6)]
}
