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
func (rec *Recording) Sharpen(ctx context.Context, a Answer, tracks []flights.Track, terrain *geo.Terrain, air AirAt, progress func(float64)) (Answer, error) {
	clip := rec.Clip
	began := time.Now()
	rec.measure()
	s := &search{start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain}
	if s.frames == 0 {
		return a, errors.New("the recording is too short")
	}
	// Refinement supplies local weather below. Asking at each track
	// midpoint would request weather worldwide before selecting a place.
	s.addCoarse(tracks, clip, nil)
	fine := rec.fine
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

// A screen belongs to one recording, ground model and weather snapshot.
// Each path has a deterministic grid order. Keep the sparse scores for
// tracks that survive the detailed lookup unchanged.
type screenKey struct {
	hex   uint32
	start float64
	tone  bool
}

type screening struct {
	points []flights.Point
	scores []float32
}

type screen map[screenKey]screening

func (f *flight) key() screenKey { return screenKey{f.track.Hex, f.path.Start, f.tone} }

func (cached screen) scores(f *flight) []float32 {
	if entry, ok := cached[f.key()]; ok && slices.Equal(entry.points, f.track.Points) {
		return entry.scores
	}
	return nil
}

// roughCandidates screens regional flights before fine localization.
func (rec *Recording) roughCandidates(ctx context.Context, tracks []flights.Track, terrain *geo.Terrain, air AirAt) ([]uint32, int, screen) {
	rec.measure()
	r := rec.coarse
	if len(r.hum.Frames) == 0 {
		return nil, 0, nil
	}
	s := search{start: r.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain}
	for _, t := range tracks {
		for _, p := range sound.Paths(t.Points) {
			s.fly(t, p, rec.Clip, air)
		}
	}
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}
	// Use the same sparse lattice as the first grid pass. Each flight
	// gets one vote, regardless of how many distinct places fit it.
	type peak struct {
		hex   uint32
		score float32
		tried int
	}
	peaks := make([]peak, len(s.flights))
	rows := make([][]float32, len(peaks))
	sound.Parallel(len(peaks), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		f := &s.flights[i]
		grid := coarseGrid
		if f.tone {
			grid = toneGrid
		}
		best := peak{hex: f.track.Hex}
		s.grid(f, func(x, y float64) {
			if int(x/grid)%2 != 0 || int(y/grid)%2 != 0 || ctx.Err() != nil {
				return
			}
			score, _, _ := s.match(r, f, f.path.Frame.LatLon(x, y), &bufs[w])
			rows[i] = append(rows[i], score)
			best.score = max(best.score, score)
			best.tried++
		})
		peaks[i] = best
	})
	slices.SortStableFunc(peaks, func(x, y peak) int { return cmp(float64(y.score), float64(x.score)) })
	// Include peaks down to half the leading amplitude, as for the
	// fine grid. Never ask for more tracks than the usual shortlist.
	var ids []uint32
	tried := 0
	for _, p := range peaks {
		tried += p.tried
	}
	for _, p := range peaks {
		if p.score < max(leastDetect, peaks[0].score/2) || len(ids) == sharpened {
			break
		}
		if !slices.Contains(ids, p.hex) {
			ids = append(ids, p.hex)
		}
	}
	cached := make(screen)
	for i, f := range s.flights {
		if len(rows[i]) > 0 {
			cached[f.key()] = screening{slices.Clone(f.track.Points), rows[i]}
		}
	}
	return ids, tried, cached
}
