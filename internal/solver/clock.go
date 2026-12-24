package solver

import (
	"math"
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
	Tone       bool    // a lone high note, not a hum
	Shift      float64 // seconds the recording's clock was moved
	Near       float64 // metres
}

// Clock tries a recording from a known spot against every flight, jets too,
// with its start moved by up to reach seconds each way. It tells when a
// recording was made, or how far off its clock is. Best first.
func Clock(clip sound.Clip, tracks []flights.Track, at geo.LatLon, terrain *geo.Terrain, air AirAt, reach float64) []Fit {
	spec := sound.Analyze(clip)
	r := sheets{spec.Ridge(sound.Hum, 0), spec.Ridge(sound.Tone, 0)}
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
				for _, tone := range []bool{false, true} {
					f.tone = tone
					_, band := r.of(f)
					if v, k, near := s.match(r, f, at, &b); float64(v) > best.Score {
						best.Score, best.Pitch, best.Tone, best.Shift, best.Near = float64(v), band.Hz(k), tone, d, near
					}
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

const (
	Sure   = 10.0   // seconds of slack that hardly matter to one flight
	spare  = 2.0    // seconds beyond the slack that the clock may be moved for a better fit
	stated = 1800.0 // seconds of slack with which the time stated still says something
	short  = 600.0  // seconds of recording in which there may well be only one flight
	unsure = 1.0    // seconds that any clock may be off
	timed  = 16     // guesses whose clock is worked out closely
)

// time improves a guess's clock together with its spot, by the flights it has.
func (s *search) time(r sheets, g Guess, slack float64, b *buffers) Guess {
	_, in := s.at(g.Clock).judge(r, g.Spot, b)
	if len(in) == 0 {
		return g
	}
	at, clock, fits := g.Spot, g.Clock, s.at(g.Clock).sum(r, g.Spot, in, b)
	for _, step := range []float64{2, 1, 0.5, 0.25} {
		for range 5 {
			moved := false
			for _, by := range []float64{-step, step} {
				if math.Abs(clock+by) > slack+spare {
					continue
				}
				c := s.at(clock + by)
				p := c.climb(r, at, in, []float64{40 * step, 10 * step}, b)
				if v := c.sum(r, p, in, b); v > fits {
					at, clock, fits, moved = p, clock+by, v, true
					break
				}
			}
			if !moved {
				break
			}
		}
	}
	if clock == g.Clock {
		return g
	}
	if n := s.at(clock).refine(r, at, b); n.Score > g.Score {
		n.Clock = clock
		return n
	}
	return g
}
