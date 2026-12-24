package solver

import (
	"context"
	"math"
	"slices"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// straightGap is a hypothesis for a missing pass, never a reported path.
// Both reports must agree with straight travel along their chord. Reject
// turns, stops and large changes in speed, and never extrapolate.
func straightGap(t flights.Track, start, end float64) *sound.Path {
	if !t.Meta.Kind().Tonal() {
		return nil
	}
	i, _ := slices.BinarySearchFunc(t.Points, start, func(p flights.Point, at float64) int { return cmp(p.T, at) })
	if i == 0 || i == len(t.Points) {
		return nil
	}
	a, b := t.Points[i-1], t.Points[i]
	dt := b.T - a.T
	if b.T < end || dt > flights.MaxBridge || dt <= flights.ReportGap {
		return nil
	}
	frame := geo.NewFrame(geo.LatLon{Lat: a.Lat, Lon: a.Lon})
	x, y := frame.XY(geo.LatLon{Lat: b.Lat, Lon: b.Lon})
	e, n, u := x/dt, y/dt, float64(b.Alt-a.Alt)/dt
	v := math.Hypot(e, n)
	if v < humSpeeds[0] || math.Abs(u) > v/5 {
		return nil
	}
	for _, p := range []flights.Point{a, b} {
		if math.Hypot(float64(p.VE)-e, float64(p.VN)-n) > v/3 {
			return nil
		}
	}
	return sound.StraightPath(a, b, e, n, u)
}

// Test inferred paths separately so they cannot change the measured
// background, win first place, or count as another observed aircraft.
func (rec *Recording) gapAlternatives(ctx context.Context, a Answer, tracks []flights.Track, terrain *geo.Terrain, air AirAt) Answer {
	if a.Slack > Sure || len(a.Matches) != 1 || a.Clear < Weak || !a.Tied() {
		return a
	}
	r := rec.fine
	s := search{start: r.hum.Start, frames: len(r.hum.Frames), terrain: terrain}
	for _, t := range tracks {
		if p := straightGap(t, rec.Clip.Start, rec.Clip.Start+rec.Clip.Duration()); p != nil {
			s.fly(t, p, rec.Clip, air)
		}
	}
	if len(s.flights) == 0 {
		return a
	}
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}
	leads, tried := s.scan(ctx, rec.coarse, bufs, nil, func(float64) {})
	a.Tried += tried
	s.detectHum, s.detectTone = a.usual[0], a.usual[1]
	guesses := make([]Guess, len(leads))
	sound.Parallel(len(leads), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		l := leads[i]
		c := s
		c.flights = []flight{*l.f}
		g := c.refine(r, l.at, &bufs[w])
		if g.Clear >= Weak && g.Score > rivalFraction*a.Score && geo.Region.Contains(g.Spot) {
			g.Interpolated = true
			g.Score = min(a.Score, g.Score)
			guesses[i] = g
		}
	})
	others := slices.Concat(a.Others, guesses)
	slices.SortStableFunc(others, func(x, y Guess) int { return cmp(y.Score, x.Score) })
	var kept []Guess
	inferred := 0
	for _, g := range others {
		if len(g.Matches) == 0 {
			continue
		}
		if g.Interpolated {
			// Reserve at least half of the alternative slots for observed tracks.
			near := func(k Guess) bool { return geo.Distance(k.Spot, g.Spot) < apart }
			if inferred >= 2 || near(a.Guess) || slices.ContainsFunc(a.Others, near) || slices.ContainsFunc(kept, near) {
				continue
			}
			inferred++
		}
		kept = append(kept, g)
		if len(kept) == 4 {
			break
		}
	}
	a.Others = kept
	return a
}
