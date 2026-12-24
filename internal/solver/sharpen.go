package solver

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// sharpened is how many aircraft it is worth getting better tracks of.
const sharpened = 30

// shortlist is the best guesses, as far as they rest on not too many aircraft, and
// those.
func (a Answer) shortlist() (guesses []Guess, by []uint32) {
	for _, g := range a.all {
		more := by
		for _, m := range g.Matches {
			if !slices.Contains(more, m.Hex) {
				more = append(more, m.Hex)
			}
		}
		if len(more) > sharpened {
			break
		}
		guesses, by = append(guesses, g), more
	}
	return guesses, by
}

// Heard lists the aircraft that Sharpen needs better tracks of.
func (a Answer) Heard() []uint32 {
	_, by := a.shortlist()
	return by
}

// Sharpen goes over the best guesses of an answer once more, with better tracks than
// they were found by. Which aircraft it can have been, and from where, rough ones
// tell; which of those fits best, they may not.
func Sharpen(ctx context.Context, clip sound.Clip, a Answer, tracks []flights.Track, terrain *geo.Terrain, air AirAt, progress func(float64)) (Answer, error) {
	began := time.Now()
	spec := sound.Analyze(clip)
	s := &search{start: spec.Start, frames: len(spec.Frames), terrain: terrain}
	if s.frames == 0 {
		return a, errors.New("the recording is too short")
	}
	for _, t := range tracks {
		for _, p := range sound.PathsEvery(t.Points, 4) {
			s.fly(t, p, clip, air)
		}
	}
	fine := sheets{spec.Ridge(sound.Hum, 0), spec.Ridge(sound.Tone, 0)}
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}
	guesses, _ := a.shortlist()
	var done atomic.Int64
	sound.Parallel(len(guesses), func(w, i int) {
		g := guesses[i]
		if ctx.Err() != nil {
			return
		}
		near := s.around(spot{at: g.Spot, clock: g.Clock})
		near.detectHum, near.detectTone = g.usual[0], g.usual[1]
		above := air(g.Spot, s.start+g.Clock)
		for k := range near.flights {
			near.flights[k].air = above
		}
		n := near.at(g.Clock).refine(fine, g.Spot, &bufs[w])
		n.Clock = g.Clock
		// One flight alone goes by the time it was placed by.
		if a.Slack > 0 && (g.Clock != 0 || n.Flights() > 1) {
			n = near.time(fine, n, a.Slack, &bufs[w])
		}
		guesses[i] = n
		progress(float64(done.Add(1)) / float64(len(guesses)))
	})
	if ctx.Err() != nil {
		return a, ctx.Err()
	}
	a.Took += time.Since(began)
	return s.finish(guesses, a, fine, air, &bufs[0])
}
