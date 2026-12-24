package solver

import (
	"math"
	"slices"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// Local alternatives may be closer together than separate grid peaks.
// Keep them at least a coarse step (allowing for projection) apart.
const partialSpacing = 35

// Use two complementary measurements of an already detected hum. These
// only propose places. Require the ordinary multi-flight score to agree.
func (rec *Recording) partialAlternatives(a Answer, tracks []flights.Track, terrain *geo.Terrain, air AirAt) Answer {
	if len(a.Matches) == 0 || a.Slack > Sure || a.Clear < Weak || rec.spec == nil {
		return a
	}
	m := a.Matches[0]
	r := rec.fine
	s := search{start: r.hum.Start + a.Clock, frames: len(r.hum.Frames), terrain: terrain, detectHum: a.usual[0], detectTone: a.usual[1]}
	for _, t := range tracks {
		for _, p := range sound.Paths(t.Points) {
			if p.Near(a.Spot, 2*audible) {
				s.fly(t, p, rec.Clip, air)
			}
		}
	}
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	var lead *flight
	above := air(a.Spot, s.start)
	for i := range s.flights {
		f := &s.flights[i]
		f.air = above
		if f.track.Hex == m.Hex && !f.tone {
			if score, pitch, _ := s.match(r, f, a.Spot, &b); float64(score) >= m.Score-1 && math.Abs(math.Log(sound.Hum.Hz(pitch)/m.Pitch)) < 0.01 {
				lead = f
			}
		}
	}
	if lead == nil {
		return a
	}
	p := rec.spec.Partials(m.Pitch)
	at, best := s.partialPeaks(r, lead, a.Spot, p)
	var candidates []Guess
	test := func(place geo.LatLon, dt float64) {
		if !geo.Region.Contains(place) || geo.Distance(place, a.Spot) < partialSpacing || slices.ContainsFunc(a.Others, func(g Guess) bool { return geo.Distance(place, g.Spot) < partialSpacing }) {
			return
		}
		c := s.at(dt)
		score, all := c.judge(r, place, &b)
		if score <= rivalFraction*a.Score || len(all) == 0 || all[0].f.track.Hex != m.Hex {
			return
		}
		g := c.guess(r, place, min(a.Score, score), all, &b)
		g.Clock = a.Clock + dt
		candidates = append(candidates, g)
	}
	if best[0] > 0 {
		// With one aircraft, a clock change can look like a displacement
		// along the flight. Keep the stated-time fit too when there is room.
		if a.Slack > unsure && len(a.Matches) == 1 {
			tm := rec.Clip.Start + rec.Clip.Duration()/2 - m.Near/340 + a.Clock
			pos, _ := lead.path.At(tm)
			frame := geo.NewFrame(at[0])
			peak := best[0]
			var delta float64
			var moved geo.LatLon
			for clock := -a.Slack; clock <= a.Slack; clock += sound.FrameHop {
				dt := clock - a.Clock
				if dt == 0 || math.Abs(a.Clock+dt) > a.Slack || tm < lead.path.Start || tm > lead.path.End() || tm+dt < lead.path.Start || tm+dt > lead.path.End() {
					continue
				}
				q, _ := lead.path.At(tm + dt)
				place := frame.LatLon(q.X-pos.X, q.Y-pos.Y)
				if !geo.Region.Contains(place) {
					continue
				}
				if _, ok := s.at(dt).hear(r, lead, place, &b); !ok {
					continue
				}
				if v := p.Fit(b.heard, b.weight)[0]; v > peak {
					peak, delta, moved = v, dt, place
				}
			}
			if delta != 0 {
				test(moved, delta)
			}
		}
		test(at[0], 0)
	}
	if best[1] > 0 {
		test(at[1], 0)
	}
	return a.keepPartials(candidates)
}

// Search the area normally merged into one peak, then halve the grid
// spacing twice. Reduce in grid order for reproducible ties.
func (s *search) partialPeaks(r sheets, lead *flight, center geo.LatLon, p sound.Partials) ([2]geo.LatLon, [2]float64) {
	fr := geo.NewFrame(center)
	var best [2]float64
	var at [2]geo.LatLon
	const stepMetres = 40
	const side = 2*int(apart/stepMetres) + 1
	var grid [side * side][2]float64
	point := func(i int) geo.LatLon {
		return fr.LatLon(float64(i%side-side/2)*stepMetres, float64(i/side-side/2)*stepMetres)
	}
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), nil}
	}
	fit := func(place geo.LatLon, b *buffers) [2]float64 {
		if geo.Region.Contains(place) {
			if _, ok := s.hear(r, lead, place, b); ok {
				return p.Fit(b.heard, b.weight)
			}
		}
		return [2]float64{}
	}
	sound.Parallel(len(grid), func(worker, i int) { grid[i] = fit(point(i), &bufs[worker]) })
	for i, pair := range grid {
		for j, v := range pair {
			if v > best[j] {
				best[j], at[j] = v, point(i)
			}
		}
	}
	for j := range at {
		if best[j] == 0 {
			continue
		}
		for _, step := range []float64{20, 10} {
			frame := geo.NewFrame(at[j])
			for x := -1.; x <= 1; x++ {
				for y := -1.; y <= 1; y++ {
					place := frame.LatLon(x*step, y*step)
					if v := fit(place, &bufs[0])[j]; v > best[j] {
						best[j], at[j] = v, place
					}
				}
			}
		}
	}

	return at, best
}

// Reserve at most two slots. Preserve distinct strong aircraft, joint
// detections and inferred paths even if a local fit has a higher score.
func (a Answer) keepPartials(candidates []Guess) Answer {
	// If nearly the entire list already describes this pass, trade
	// only one slot so both sides and alternative clocks stay represented.
	limit := 2
	same := 0
	for _, h := range a.Rivals() {
		if h.Matches[0].Hex == a.Matches[0].Hex {
			same++
		}
	}
	if same >= 3 {
		limit = 1
	}
	var keep []Guess
	for _, g := range candidates {
		if len(keep) == limit || slices.ContainsFunc(keep, func(h Guess) bool { return geo.Distance(h.Spot, g.Spot) < partialSpacing }) {
			continue
		}
		if len(a.Others)+len(keep) == 4 {
			seen := map[uint32]bool{a.Matches[0].Hex: true}
			idx := -1
			// Prefer replacing weak matches, then clock variants and nearby
			// duplicates. A distant peak may be on the other side of the track.
			cost := math.Inf(1)
			for i, h := range a.Others {
				id := h.Matches[0].Hex
				if !h.Interpolated && len(h.Matches) == 1 {
					d := math.Inf(1)
					if h.Score <= rivalFraction*a.Score {
						d = -1
					} else if seen[id] && h.Score <= g.Score+1 {
						d = geo.Distance(h.Spot, a.Spot)
						if h.Clock != a.Clock {
							d = 0
						}
					}
					if d <= cost && !math.IsInf(d, 1) {
						idx, cost = i, d
					}
				}
				for _, match := range h.Matches {
					seen[match.Hex] = true
				}
			}
			if idx < 0 {
				continue
			}
			a.Others = slices.Delete(slices.Clone(a.Others), idx, idx+1)
		}
		keep = append(keep, g)
	}
	if len(keep) > 0 {
		a.Others = slices.Concat(a.Others, keep)
		slices.SortStableFunc(a.Others, func(x, y Guess) int { return cmp(y.Score, x.Score) })
	}
	return a
}
