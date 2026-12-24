package solver

import (
	"math"
	"slices"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// For a high pass, the two sides can be almost indistinguishable from
// directly underneath. Test the middle against the same flights and audio.
func (s *search) finish(guesses []Guess, a Answer, r sheets, air AirAt, b *buffers) (Answer, error) {
	a, err := conclude(guesses, a)
	if err != nil || len(a.Matches) != 1 {
		return a, err
	}
	main := a.Matches[0]
	for _, g := range a.Rivals() {
		if len(g.Matches) != 1 || g.Matches[0].Hex != main.Hex || g.Clock != a.Clock {
			continue
		}
		d := geo.Distance(a.Spot, g.Spot)
		if d < 2*apart || d > min(main.Near, g.Matches[0].Near) {
			continue
		}
		frame := geo.NewFrame(a.Spot)
		x, y := frame.XY(g.Spot)
		mid := frame.LatLon(x/2, y/2)
		c := s.around(spot{at: mid, clock: a.Clock}).at(a.Clock)
		c.detectHum, c.detectTone = a.usual[0], a.usual[1]
		above := air(mid, c.start)
		for i := range c.flights {
			c.flights[i].air = above
		}
		total, all := c.judge(r, mid, b)
		if len(all) != 1 || all[0].f.track.Hex != main.Hex || total <= rivalFraction*a.Score {
			continue
		}
		n := c.guess(r, mid, total, all, b)
		n.Clock = a.Clock
		return conclude(append(a.all, n), a)
	}
	return a, nil
}

// A different aircraft can win on a short, loud stretch alone. When
// strong single-flight matches are tied, check whether another flight
// explains substantially more of the recording, allowing gradual RPM drift.
func (a Answer) comparePasses() (Answer, error) {
	if a.sustained <= 0 || a.Clear < Weak {
		return a, nil
	}
	best := a.Guess
	for _, g := range a.Rivals() {
		if g.Clear >= Weak && g.Matches[0].Hex != a.Matches[0].Hex && g.sustained > best.sustained {
			best = g
		}
	}
	// Require a lead as large as a detection. Don't displace a better
	// candidate (e.g. several aircraft) which this test cannot score.
	if best.sustained-a.sustained <= leastDetect {
		return a, nil
	}
	for _, g := range a.Rivals() {
		if g.Score >= best.Score && (g.sustained <= 0 || g.Clear < Weak) {
			return a, nil
		}
	}
	// Use the difference in support, not the absolute score: searching
	// over changing pitches improves even noise. Cap the penalty so
	// that the original best remains visible as a rival.
	for i := range a.all {
		g := &a.all[i]
		if g.Score <= rivalFraction*a.Score {
			break
		}
		if g.sustained > 0 {
			g.Score -= min((1-rivalFraction)*g.Score, math.Max(0, best.sustained-g.sustained))
		}
	}
	return conclude(a.all, a)
}

// A high pass may fit directly below the aircraft, even if a second
// peak is missing. A single pass also cannot separate clock error from displacement
// along the track. Sample the centres of the two outer thirds of the
// clock interval, reserving the centre and existing rivals first.
func (rec *Recording) passAlternatives(a Answer, tracks []flights.Track, terrain *geo.Terrain, air AirAt) Answer {
	if a.Clock != 0 || a.Slack > Sure || len(a.Matches) != 1 || a.Clear < Weak || len(a.Rivals()) == 4 {
		return a
	}
	r := rec.fine
	s := search{start: r.hum.Start, frames: len(r.hum.Frames), terrain: terrain, detectHum: a.usual[0], detectTone: a.usual[1]}
	for _, t := range tracks {
		for _, p := range sound.Paths(t.Points) {
			if p.Near(a.Spot, 2*audible) {
				s.fly(t, p, rec.Clip, air)
			}
		}
	}
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	var path *sound.Path
	var when float64
	closest := math.Inf(1)
	for i := range s.flights {
		f := &s.flights[i]
		if f.track.Hex != a.Matches[0].Hex {
			continue
		}
		if _, ok := s.hear(r, f, a.Spot, &b); !ok {
			continue
		}
		for j, h := range b.heard {
			if b.weight[j] > 0 && h.Distance < closest {
				closest = h.Distance
				path = f.path
				when = s.start + float64(j)*sound.FrameHop - h.Distance/340
			}
		}
	}
	if path == nil {
		return a
	}
	base, v := path.At(when)
	frame := geo.NewFrame(a.Spot)
	rivals := a.Rivals()
	var extra []Guess
	test := func(at geo.LatLon, clock, spacing float64) {
		if !geo.Region.Contains(at) || geo.Distance(at, a.Spot) < spacing || slices.ContainsFunc(rivals, func(g Guess) bool { return geo.Distance(at, g.Spot) < spacing }) {
			return
		}
		c := s.at(clock)
		above := air(at, c.start)
		for i := range c.flights {
			c.flights[i].air = above
		}
		score, all := c.judge(r, at, &b)
		if score <= rivalFraction*a.Score || len(all) != 1 || all[0].f.track.Hex != a.Matches[0].Hex {
			return
		}
		g := c.guess(r, at, min(score, a.Score), all, &b)
		g.Clock = clock
		extra = append(extra, g)
	}
	// Near the path the side is poorly constrained. Project onto the
	// tangent, keeping the position along the path fixed.
	x, y := path.Frame.XY(a.Spot)
	speed := math.Hypot(v.X, v.Y)
	if speed > 0 {
		cross := ((x-base.X)*v.Y - (y-base.Y)*v.X) / speed
		if math.Abs(cross) < closest/2 {
			// The ground track gives a specific line to test. Separate it
			// from existing guesses by at least one second of travel.
			test(frame.LatLon(-cross*v.Y/speed, cross*v.X/speed), 0, max(speed, coarseGrid/2))
		}
	}
	if a.Slack > unsure {
		for _, fraction := range []float64{-2. / 3, 2. / 3} {
			clock := fraction * a.Slack
			pos, _ := path.At(when + clock)
			test(frame.LatLon(pos.X-base.X, pos.Y-base.Y), clock, apart/2)
		}
	}
	if len(extra) == 0 {
		return a
	}
	byScore := func(x, y Guess) int { return cmp(y.Score, x.Score) }
	slices.SortStableFunc(extra, byScore)
	kept := slices.Concat(rivals, extra[:min(len(extra), 4-len(rivals))])
	slices.SortStableFunc(kept, byScore)
	kept = append(kept, a.Others[len(rivals):]...)
	a.Others = kept[:min(4, len(kept))]
	return a
}

// If several places already represent the same secondary aircraft, give
// one slot to a different plausible flight with evidence of changing RPM.
// Keep both sides of the leading pass, and never replace a unique aircraft.
func (rec *Recording) driftAlternative(a Answer, tracks []flights.Track, terrain *geo.Terrain, air AirAt) Answer {
	if len(a.Rivals()) < 4 || len(a.Matches) != 1 || a.Clear < Weak || a.Slack > Sure || rec.Clip.Duration() > 2*passReach {
		return a
	}
	seen := map[uint32]bool{a.Matches[0].Hex: true}
	replace := -1
	for i, g := range a.Others {
		if len(g.Matches) != 1 || g.Interpolated {
			for _, m := range g.Matches {
				seen[m.Hex] = true
			}
			continue
		}
		id := g.Matches[0].Hex
		if seen[id] && id != a.Matches[0].Hex {
			replace = i
		}
		seen[id] = true
	}
	if replace < 0 {
		return a
	}
	r := rec.fine
	s := search{start: r.hum.Start, frames: len(r.hum.Frames), terrain: terrain}
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	var best Guess
	var gain float64
	for _, g := range a.all {
		if g.Score <= rivalFraction*a.Score {
			break
		}
		if len(g.Matches) != 1 || g.sustained <= 0 || g.Clear < Weak || seen[g.Matches[0].Hex] || !geo.Region.Contains(g.Spot) {
			continue
		}
		c := s.at(g.Clock)
		for _, t := range tracks {
			if t.Hex != g.Matches[0].Hex {
				continue
			}
			for _, p := range sound.Paths(t.Points) {
				f := newFlight(t, p, rec.Clip, air)
				if _, ok := c.hear(r, &f, g.Spot, &b); !ok {
					continue
				}
				_, pitch := r.hum.Match(b.heard, b.weight, b.acc)
				if v := r.hum.DriftGain(b.heard, b.weight, pitch); v > gain {
					best, gain = g, v
				}
			}
		}
	}
	if gain > 0 {
		a.Others = slices.Clone(a.Others)
		a.Others[replace] = best
		slices.SortStableFunc(a.Others, func(x, y Guess) int { return cmp(y.Score, x.Score) })
	}
	return a
}
