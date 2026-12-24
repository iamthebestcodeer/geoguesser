// Package game makes rounds: a hidden spot, and what it heard.
package game

import (
	"errors"
	"math"
	"math/rand/v2"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
)

// Level sets how much noise covers the aircraft and how many can be heard.
type Level int

const (
	Easy Level = iota
	Normal
	Hard
	Indoors // only to measure the solver with
)

func (l Level) String() string { return [...]string{"Easy", "Normal", "Hard", "Indoors"}[l] }

// IndoorNoise is the noise of the Indoors level: 9 is a quiet home.
var IndoorNoise = 9.0

func (l Level) noise() float64 { return [...]float64{1.5, 4, 9, IndoorNoise}[l] }

// Length is how long a round's recording is.
var Length = 150 * time.Second

// Round is a recording to place.
type Round struct {
	Clip   sound.Clip
	Tracks []flights.Track // everything flying around then
	// Spot is where the recording was made. Known is false for a recording of
	// the player's own whose spot they have not marked.
	Spot  geo.LatLon
	Known bool
	Level Level
	// Slack is how many seconds the clip's start may be off.
	Slack float64
	World bool // Tracks are from everywhere
	// Exact gets better tracks of a few aircraft, where Tracks are rough ones.
	Exact flights.Exact
}

// Source is where flights come from.
type Source interface {
	Span() (from, to time.Time)
	Between(a, b float64) []flights.Track
}

// ErrNoFlights means the window holds too little to make a round of.
var ErrNoFlights = errors.New("not enough propeller flights collected yet")

// New hides a spot somewhere that heard propeller aircraft at some time in the
// window, and simulates the recording.
func New(src Source, terrain *geo.Terrain, air solver.AirAt, level Level, rng *rand.Rand) (Round, error) {
	from, to := src.Span()
	a, b := float64(from.UnixMilli())/1000+solver.Before, float64(to.UnixMilli())/1000-Length.Seconds()-15
	if from.IsZero() || b <= a {
		return Round{}, ErrNoFlights
	}
	want := 2 // aircraft to hear: one alone leaves two mirrored answers
	for try := range 600 {
		if try == 400 {
			want = 1
		}
		start := a + rng.Float64()*(b-a)
		r, n := attempt(src, terrain, air, start, rng)
		if n < want {
			continue
		}
		return Record(r.Tracks, r.Spot, start, terrain, air, level, rng), nil
	}
	return Round{}, ErrNoFlights
}

func attempt(src Source, terrain *geo.Terrain, air solver.AirAt, start float64, rng *rand.Rand) (Round, int) {
	end := start + Length.Seconds()
	r := Round{Tracks: src.Between(start-solver.Before, end+15), Known: true}
	r.Clip.Start = start
	var props []*sound.Path
	for _, t := range r.Tracks {
		if t.Meta.Kind() == flights.Propeller || t.Meta.Kind() == flights.Helicopter {
			props = append(props, sound.Paths(t.Points)...)
		}
	}
	if len(props) == 0 {
		return r, 0
	}
	// Beside a random flight, at a random moment of the middle of the clip.
	p := props[rng.IntN(len(props))]
	pos, vel := p.At(start + (0.15+0.7*rng.Float64())*Length.Seconds())
	speed := math.Hypot(vel.X, vel.Y)
	if speed < 25 {
		return r, 0
	}
	off := 300 + 3000*rng.Float64()
	if rng.IntN(2) == 0 {
		off = -off
	}
	r.Spot = p.Frame.LatLon(pos.X-vel.Y/speed*off, pos.Y+vel.X/speed*off)
	if !geo.Region.Contains(r.Spot) || terrain.Elevation(r.Spot) < 1.5 { // not at sea
		return r, 0
	}
	n := 0
	heard := make([]sound.Heard, int(Length.Seconds()))
	above := air(r.Spot, start)
	for _, p := range props {
		p.Hear(ear(p, r.Spot, terrain), start, 1, above, heard)
		lo, hi, near := 9.0, 0.0, math.Inf(1)
		for _, h := range heard {
			if h.OK && h.Distance < 6000 {
				lo, hi, near = min(lo, h.Shift), max(hi, h.Shift), min(near, h.Distance)
			}
		}
		// It has to pass by, so its pitch visibly falls.
		if near < 4000 && hi-lo > 0.12 {
			n++
		}
	}
	return r, n
}

func ear(p *sound.Path, at geo.LatLon, terrain *geo.Terrain) sound.Vec {
	x, y := p.Frame.XY(at)
	return sound.Vec{X: x, Y: y, Z: terrain.Elevation(at) + 1.5}
}

// Record simulates what a spot hears of the flights from start on.
func Record(tracks []flights.Track, spot geo.LatLon, start float64, terrain *geo.Terrain, air solver.AirAt, level Level, rng *rand.Rand) Round {
	r := Round{Tracks: tracks, Spot: spot, Known: true, Level: level}
	// The weather is never quite what the forecast says.
	real := air(spot, start).Off(1.2*rng.NormFloat64(), 1.5*rng.NormFloat64(), 1.5*rng.NormFloat64())
	var src []sound.Source
	for _, t := range r.Tracks {
		k := t.Meta.Kind()
		pitch, gain := 72+70*rng.Float64(), 0.6+0.8*rng.Float64()
		if k == flights.Jet {
			// Few whine, and more faintly. The roar of the rest is left out.
			if rng.IntN(4) > 0 {
				continue
			}
			pitch, gain = 280+300*rng.Float64(), 0.1+0.3*rng.Float64()
		}
		for _, p := range sound.Paths(t.Points) {
			src = append(src, sound.Source{Path: p, Pitch: pitch, Gain: gain, Air: real, Tone: k == flights.Jet})
		}
	}
	make := sound.Synthesize
	if level == Indoors {
		make = sound.SynthesizeIndoors
	}
	r.Clip = make(src, func(p *sound.Path) sound.Vec { return ear(p, spot, terrain) },
		start, Length.Seconds(), level.noise(), rng.Uint64())
	return r
}

// Points scores a guess: 5000 on the spot, a third of it 10 km off.
func Points(metres float64) int {
	return int(math.Round(5000 * math.Exp(-max(0, metres-50)/9000)))
}
