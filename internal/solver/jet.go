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
func (rec *Recording) turningJet(ctx context.Context, slack float64, tracks []flights.Track, fetch TrackLookup, terrain *geo.Terrain, air AirAt, a Answer) (Answer, *flight, error) {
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
		return a, nil, ctx.Err()
	}
	if peak.score < usual+leastVote {
		return a, nil, ErrNothing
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
		return a, nil, ctx.Err()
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
			return a, nil, err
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
		return a, nil, ctx.Err()
	}
	// Searching many clocks gives chance alignments more opportunities.
	// Require the same minimum clearance as a credible single match.
	if !slices.ContainsFunc(guesses, func(g Guess) bool { return g.Clear >= minClear }) {
		return a, nil, ErrNothing
	}
	// Remember the exact stretch used by the winning hypothesis.
	winner := slices.MaxFunc(order, func(i, j int) int { return cmp(guesses[i].Score, guesses[j].Score) })
	ans, err := conclude(guesses, a)
	return ans, leads[winner].f, err
}

// Refine only the winning pass after comparison with the stated-time
// grid. Never promote another aircraft by weakening the leading fit.
func (rec *Recording) refineTurn(ctx context.Context, a Answer, f flight, terrain *geo.Terrain, air AirAt) (Answer, error) {
	if len(a.Matches) != 1 || a.Matches[0].Hex != f.track.Hex || rec.spec == nil {
		return a, nil
	}
	start := rec.fine.hum.Start + a.Clock
	if start < f.path.Start || start > f.path.End() {
		return a, nil
	}
	f.air = air(a.Spot, start)
	if rec.TurnAir != nil {
		if local := rec.TurnAir(ctx, a.Spot, start); local != nil {
			f.air = local
		}
	}
	f.path = turnCourse(&f, start, rec.Clip.Duration())
	s := search{start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain, detectTone: a.usual[1], detectHum: a.usual[0], flights: []flight{f}}
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}
	n := rec.polishJet(ctx, &s, a.Guess, a.Slack, bufs)
	if ctx.Err() != nil {
		return a, ctx.Err()
	}
	if len(a.all) > 1 && n.Score <= a.all[1].Score {
		// If the smooth fit would lose to another aircraft, check the
		// narrow peak at the same clock before falling back.
		c, b := s.at(n.Clock), &bufs[0]
		q, _ := climb(n.Spot, []float64{10, 5}, func(q geo.LatLon) float32 {
			v, _, _ := c.match(rec.fine, &c.flights[0], q, b)
			return v
		})
		total, all := c.judge(rec.fine, q, b)
		if total <= a.all[1].Score || geo.Distance(a.Spot, q) >= apart {
			return a, nil
		}
		clock := n.Clock
		n = c.guess(rec.fine, q, total, all, b)
		n.Clock = clock
	}
	a.all[0] = n
	return conclude(a.all, a)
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

// During a bank the reported velocity and the sequence of positions
// can disagree by several degrees. Use adjacent positions to check the
// reported course. Keep the reported speed, since small timestamp errors
// would otherwise create large spurious changes in pitch.
func turnCourse(f *flight, start, duration float64) *sound.Path {
	// Keep the projection local even when the requested archive spans an hour.
	var points []flights.Point
	for _, p := range f.track.Points {
		if p.T >= max(f.path.Start, start-Before-flights.ReportGap) && p.T <= min(f.path.End()+.5, start+duration+flights.ReportGap) {
			points = append(points, p)
		}
	}
	// In a steady bank the mean of the endpoint velocity directions
	// points along the chord. If the reported vectors already agree to
	// within a degree, replacing them would blur the start and end of
	// each bank. Ignore long intervals and nearly stationary reports.
	var sum float64
	var count, inconsistent int
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if b.T-a.T < 1 || b.T-a.T > 5 {
			continue
		}
		x, y := geo.NewFrame(geo.LatLon{Lat: a.Lat, Lon: a.Lon}).XY(geo.LatLon{Lat: b.Lat, Lon: b.Lon})
		vx, vy := float64(a.VE+b.VE), float64(a.VN+b.VN)
		if math.Hypot(x, y) < 1 || math.Hypot(vx, vy) < 1 {
			continue
		}
		angle := math.Atan2(x*vy-y*vx, x*vx+y*vy)
		if math.Abs(angle) > math.Pi/180 {
			inconsistent++
		}
		sum += angle * angle
		count++
	}
	if count >= 3 && sum <= float64(count)*(math.Pi/180)*(math.Pi/180) {
		return f.path
	}
	// An isolated bad velocity affects at most two adjacent chords.
	// Keep the centred estimate for isolated errors and sparse fixes.
	if inconsistent > 2 {
		fitHeadings(points)
	} else {
		for i := 1; i+1 < len(points); i++ {
			a, p, b := points[i-1], &points[i], points[i+1]
			if p.T-a.T < 1 || b.T-p.T < 1 || b.T-a.T > 10 {
				continue
			}
			fr := geo.NewFrame(geo.LatLon{Lat: a.Lat, Lon: a.Lon})
			x, y := fr.XY(geo.LatLon{Lat: b.Lat, Lon: b.Lon})
			speed := math.Hypot(float64(p.VE), float64(p.VN))
			d := math.Hypot(x, y)
			if d < 1 || math.Abs(d/(b.T-a.T)-speed) > .15*speed {
				continue
			}
			p.VE, p.VN = float32(x*speed/d), float32(y*speed/d)
		}
	}
	for _, path := range sound.Paths(points) {
		if path.Start <= start && path.End() >= start {
			return path
		}
	}
	return f.path
}

// Fit position separately for clocks within four seconds. Even a
// fraction of a second can change the inferred range during a bank.
func (rec *Recording) polishJet(ctx context.Context, s *search, g Guess, slack float64, bufs []buffers) Guess {
	var fits [33]spot
	sound.Parallel(len(fits), func(w, i int) {
		clock := g.Clock + float64(i-len(fits)/2)*.25
		if math.Abs(clock) > slack || ctx.Err() != nil {
			return
		}
		c, b := s.at(clock), &bufs[w]
		q, v := climb(g.Spot, []float64{100, 50, 25, 10}, func(q geo.LatLon) float32 {
			if _, ok := c.hear(rec.fine, &c.flights[0], q, b); !ok {
				return 0
			}
			return rec.spec.Whine(b.heard, b.weight, g.Matches[0].Pitch)
		})
		fits[i] = spot{at: q, clock: clock, score: v}
	})
	// Resolve the top of the smooth peak to a fraction of a clock
	// step. Interpolate only inside a single, well sampled maximum.
	k := 0
	for i := range fits {
		if fits[i].score > fits[k].score {
			k = i
		}
	}
	peak := fits[k]
	if peak.score <= 0 {
		return g
	}
	if k > 0 && k+1 < len(fits) {
		l, r := fits[k-1], fits[k+1]
		curvature := 2*peak.score - l.score - r.score
		if curvature > 0 && l.score > 0 && r.score > 0 && geo.Distance(l.at, r.at) < apart {
			fraction := float64(r.score-l.score) / (2 * float64(curvature))
			peak.clock += .25 * fraction
			frame := geo.NewFrame(peak.at)
			x0, y0 := frame.XY(l.at)
			x1, y1 := frame.XY(r.at)
			peak.at = frame.LatLon((x1-x0)*fraction/2, (y1-y0)*fraction/2)
		}
	}
	c := s.at(peak.clock)
	b := &bufs[0]
	total, all := c.judge(rec.fine, peak.at, b)
	out := c.guess(rec.fine, peak.at, total, all, b)
	out.Clock = peak.clock
	if out.Score >= rivalFraction*g.Score && out.Clear >= minClear && (geo.Distance(g.Spot, peak.at) < apart || out.Score > g.Score) {
		return out
	}
	return g
}

// fitHeadings reconciles the reported velocity directions with the
// displacements between fixes. For a constant-speed circular arc the
// chord bisects the endpoint headings. If its angular residual is e,
// the two heading corrections should sum to 2e. Minimize the squared
// corrections plus the squared errors in those sums. The resulting
// normal equations are tridiagonal. Preserve speed and vertical rate.
func fitHeadings(points []flights.Point) {
	type row struct {
		diag, rhs float64
		linked    bool
	}
	eq := make([]row, len(points))
	for i := range eq {
		eq[i].diag = 1
	}
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		dt := b.T - a.T
		if dt < 1 || dt > 5 {
			continue
		}
		x, y := geo.NewFrame(geo.LatLon{Lat: a.Lat, Lon: a.Lon}).XY(geo.LatLon{Lat: b.Lat, Lon: b.Lon})
		vx, vy := float64(a.VE+b.VE), float64(a.VN+b.VN)
		speed := math.Hypot(vx, vy) / 2
		if speed < 1 || math.Abs(math.Hypot(x, y)/dt-speed) > .15*speed {
			continue
		}
		err := math.Atan2(y*vx-x*vy, x*vx+y*vy)
		if math.Abs(err) > math.Pi/12 {
			continue
		}
		eq[i].linked = true
		for j := i - 1; j <= i; j++ {
			eq[j].diag++
			eq[j].rhs += 2 * err
		}
	}
	for i, r := range eq {
		if r.linked {
			prev := eq[i-1]
			eq[i].diag -= 1 / prev.diag
			eq[i].rhs -= prev.rhs / prev.diag
		}
	}
	next := 0.0
	for i := len(points) - 1; i >= 0; i-- {
		r := eq[i]
		angle := (r.rhs - next) / r.diag
		sn, cs := math.Sincos(angle)
		p := &points[i]
		x, y := float64(p.VE), float64(p.VN)
		p.VE, p.VN = float32(cs*x-sn*y), float32(sn*x+cs*y)
		next = 0
		if r.linked {
			next = angle
		}
	}
}
