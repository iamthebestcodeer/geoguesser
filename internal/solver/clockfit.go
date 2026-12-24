package solver

import (
	"slices"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// A single straight pass mostly trades clock error for displacement along
// the path. Only re-open close contests between strong, sustained passes.
// Give each the same clock search, then check the proposed winner against
// all traffic. Never assume the best clock found is the recorder's offset.
func (rec *Recording) clockFits(a Answer, tracks []flights.Track, terrain *geo.Terrain, air AirAt) Answer {
	if a.Slack <= unsure || a.Slack > Sure || a.Clear < Weak || a.sustained <= 0 || !a.Tied() {
		return a
	}
	n := 1
	for _, g := range a.Rivals() {
		if g.Score < a.Score-1 || g.sustained <= 0 || g.Clear < Weak {
			break
		}
		n++
	}
	if n < 2 {
		return a
	}
	r := rec.fine
	s := search{start: r.hum.Start, frames: len(r.hum.Frames), terrain: terrain}
	for _, t := range tracks {
		for _, path := range sound.Paths(t.Points) {
			s.fly(t, path, rec.Clip, air)
		}
	}
	shifted := make([]Guess, n)
	sound.Parallel(n, func(_, i int) {
		g := a.all[i]
		b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
		c := s
		c.flights = nil
		above := air(g.Spot, s.start)
		for _, f := range s.flights {
			if f.track.Hex == g.Matches[0].Hex && !f.tone {
				f.air = above
				c.flights = append(c.flights, f)
			}
		}
		c.detectHum, c.detectTone = g.usual[0], g.usual[1]
		shifted[i] = c.time(r, g, a.Slack, &b)
	})

	best := a.bestClockFit(shifted)
	if best.Score == 0 || geo.Distance(best.Spot, a.Spot) < apart {
		return a
	}
	c := s.around(spot{at: best.Spot, clock: best.Clock}).at(best.Clock)
	c.detectHum, c.detectTone = best.usual[0], best.usual[1]
	above := air(best.Spot, c.start)
	for i := range c.flights {
		c.flights[i].air = above
	}
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	total, all := c.judge(r, best.Spot, &b)
	if total <= a.Score || len(all) == 0 || all[0].f.track.Hex != best.Matches[0].Hex {
		return a
	}
	g := c.guess(r, best.Spot, total, all, &b)
	g.Clock = best.Clock
	out, _ := conclude(append(slices.Clone(a.all), g), a)
	return out
}

// Keep each original background penalty. Require more than one score
// unit of gain and reject fits that lose sustained support across the clip.
func (a Answer) bestClockFit(shifted []Guess) Guess {
	var best Guess
	for i, h := range shifted {
		if len(h.Matches) != 1 || h.Clock == a.all[i].Clock || h.Clock < -a.Slack || h.Clock > a.Slack || !geo.Region.Contains(h.Spot) || h.sustained < a.sustained-1 {
			continue
		}
		g := a.all[i]
		gain := h.Matches[0].Score - g.Matches[0].Score
		if gain <= 1 || g.Score+gain <= max(best.Score, a.Score) {
			continue
		}
		h.Score = g.Score + gain
		best = h
	}

	return best
}
