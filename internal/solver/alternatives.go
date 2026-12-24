package solver

import (
	"math"

	"geoguesser/internal/geo"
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
