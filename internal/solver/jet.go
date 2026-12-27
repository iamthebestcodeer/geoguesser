package solver

import (
	"context"
	"math"
	"slices"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// A straight pass trades a change of clock for displacement along the
// course. When no two flights agree, try the strongest isolated whine
// against bends where the turn itself dominates the Doppler sweep.
func (rec *Recording) turningJet(ctx context.Context, slack float64, tracks []flights.Track, fetch TrackLookup, terrain *geo.Terrain, air AirAt, a Answer) (Answer, error) {
	rows, usual := passes(ctx, rec.coarse.tone, toneSpeeds, toneDists, perTone, func(float64) {})
	var peak pass
	var speed float64
	for k, row := range rows {
		for _, p := range row {
			if p.score > peak.score {
				peak, speed = p, toneSpeeds[k]
			}
		}
	}
	if ctx.Err() != nil {
		return a, ctx.Err()
	}
	if peak.score < usual+leastVote {
		return a, ErrNothing
	}
	s := search{start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain, detectTone: usual, detectHum: leastDetect}
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}
	scan := func(tracks []flights.Track, rough bool) []lead {
		rows := make([][]lead, len(tracks))
		counts := make([]int, len(tracks))
		sound.Parallel(len(tracks), func(w, i int) {
			t := tracks[i]
			if k := t.Meta.Kind(); k != flights.Jet && k != flights.Fast || ctx.Err() != nil {
				return
			}
			points := t.Points
			if rough {
				points = chordMidpoints(points)
			}
			for _, path := range sound.Paths(points) {
				f := newFlight(t, path, rec.Clip, air)
				f.tone = true
				rows[i], counts[i] = s.turnLeads(ctx, rec.coarse, &f, peak, speed, slack, &bufs[w], rows[i], counts[i])
			}
		})
		for _, n := range counts {
			a.Tried += n
		}
		all := slices.Concat(rows...)
		slices.SortStableFunc(all, func(x, y lead) int { return cmp(float64(y.score), float64(x.score)) })
		return all[:min(hopeful, len(all))]
	}
	leads := scan(tracks, fetch != nil)
	if ctx.Err() != nil {
		return a, ctx.Err()
	}
	if fetch != nil && len(leads) > 0 {
		var ids []uint32
		for _, l := range leads {
			if !slices.Contains(ids, l.f.track.Hex) {
				ids = append(ids, l.f.track.Hex)
			}
			if len(ids) == sharpened {
				break
			}
		}
		_, exact, err := fetch(ids)
		if err != nil {
			return a, err
		}
		// A corrected heading can move the best fit to another part of the
		// turn. Repeat the geometry on confirmed tracks before ranking.
		leads = scan(exact, false)
	}
	guesses := make([]Guess, len(leads))
	order := make([]int, len(leads))
	sound.Parallel(len(leads), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		order[i] = i
		l := leads[i]
		c := s
		c.flights = []flight{*l.f}
		c.flights[0].air = air(l.at, c.start+l.clock)
		g := c.at(l.clock).refine(rec.fine, l.at, &bufs[w])
		g.Clock = l.clock
		guesses[i] = g
	})
	// Keep each clock fit on the very same stretch, including when a
	// flight disappears and returns to the same area later.
	slices.SortStableFunc(order, func(i, j int) int { return cmp(guesses[j].Score, guesses[i].Score) })
	sound.Parallel(min(timed, len(order)), func(w, k int) {
		i := order[k]
		g := guesses[i]
		if len(g.Matches) == 0 || ctx.Err() != nil {
			return
		}
		c := s
		c.flights = []flight{*leads[i].f}
		c.flights[0].air = air(g.Spot, c.start+g.Clock)
		guesses[i] = c.time(rec.fine, g, slack, &bufs[w])
	})
	if ctx.Err() != nil {
		return a, ctx.Err()
	}
	// Searching many clocks gives chance alignments more opportunities.
	// Require the same minimum clearance as a credible single match.
	if !slices.ContainsFunc(guesses, func(g Guess) bool { return g.Clear >= minClear }) {
		return a, ErrNothing
	}
	return conclude(guesses, a)
}

func (s *search) turnLeads(ctx context.Context, r sheets, f *flight, p pass, speedHint, slack float64, buf *buffers, out []lead, tried int) ([]lead, int) {
	// The straight template estimates radial acceleration, not range.
	// Search slant ranges independently, accounting for sound travel.
	for dist := 400.0; dist <= audible; dist += 300 {
		if ctx.Err() != nil {
			return out, tried
		}
		left := p.at - dist/338
		lo := max(-slack, f.path.Start-s.start-left)
		hi := min(slack, f.path.End()-s.start-left)
		for dt := math.Ceil(lo); dt <= hi; dt += 2 {
			t := s.start + dt + left
			pos, v := f.path.At(t)
			speed := math.Hypot(v.X, v.Y)
			if speed < speedHint/1.2 || speed > speedHint*1.2 {
				continue
			}
			_, a := f.path.At(t - min(p.at, 30))
			_, b := f.path.At(t + min(float64(s.frames)*sound.FrameHop-p.at, 30))
			if a.X*b.X+a.Y*b.Y > math.Cos(35*math.Pi/180)*math.Hypot(a.X, a.Y)*math.Hypot(b.X, b.Y) {
				continue
			}
			_, v0 := f.path.At(t - 8)
			_, v1 := f.path.At(t + 8)
			omega := (v.X*(v1.Y-v0.Y) - v.Y*(v1.X-v0.X)) / (16 * speed * speed)
			at := f.path.Frame.LatLon(pos.X, pos.Y)
			up := pos.Z - s.terrain.Rough(at)
			if up > 1.12*dist {
				continue
			}
			off := math.Sqrt(max(0, dist*dist-up*up))
			// At closest approach the range acceleration is v²/r plus
			// the outward component of the aircraft's acceleration. Only
			// the outside of a turn can add at least as much as v²/r.
			side := -math.Copysign(1, omega)
			radial := speed*speed/dist - side*omega*speed*off/dist
			if -side*omega*off < speed {
				continue
			}
			expected := speedHint * speedHint / p.dist
			if radial < expected/2 || radial > expected*2 {
				continue
			}
			q := f.path.Frame.LatLon(pos.X-side*v.Y/speed*off, pos.Y+side*v.X/speed*off)
			if !geo.Region.Contains(q) {
				continue
			}
			// A straight template can misplace the centre by a few seconds.
			for delta := -3.0; delta <= 3; delta += 1.5 {
				clock := dt + delta
				if math.Abs(clock) > slack {
					continue
				}
				tried++
				score, _, _ := s.at(clock).match(r, f, q, buf)
				if score < s.detectTone+leastVote || len(out) == perPath && score <= out[len(out)-1].score {
					continue
				}
				l := lead{f, spot{at: q, clock: clock, score: score}}
				dup := slices.IndexFunc(out, func(o lead) bool { return math.Abs(o.clock-clock) < clockStep && geo.Distance(o.at, q) < apart })
				if dup >= 0 {
					if out[dup].score >= score {
						continue
					}
					out = slices.Delete(out, dup, dup+1)
				}
				i := slices.IndexFunc(out, func(o lead) bool { return score > o.score })
				if i < 0 {
					i = len(out)
				}
				out = slices.Insert(out, i, l)
				out = out[:min(len(out), perPath)]
			}
		}
	}
	return out, tried
}

// Quick estimates heading across two consecutive intervals. Use each
// individual chord at its own midpoint to retain tight turns. Do not
// bridge gaps or manufacture more speed from uncertain report times.
func chordMidpoints(ps []flights.Point) []flights.Point {
	var out []flights.Point
	for i := 1; i < len(ps); i++ {
		a, p := ps[i-1], ps[i]
		dt := p.T - a.T
		if dt < 1 || dt > flights.ReportGap {
			continue
		}
		frame := geo.NewFrame(geo.LatLon{Lat: a.Lat, Lon: a.Lon})
		x, y := frame.XY(geo.LatLon{Lat: p.Lat, Lon: p.Lon})
		speed := (math.Hypot(float64(p.VE), float64(p.VN)) + math.Hypot(float64(a.VE), float64(a.VN))) / 2
		scale := speed / math.Max(1, math.Hypot(x, y))
		mid := frame.LatLon(x/2, y/2)
		out = append(out, flights.Point{
			T: a.T + dt/2, Lat: mid.Lat, Lon: mid.Lon, Alt: (a.Alt + p.Alt) / 2,
			VE: float32(x * scale), VN: float32(y * scale), VU: (p.Alt - a.Alt) / float32(dt),
		})
	}
	return out
}
