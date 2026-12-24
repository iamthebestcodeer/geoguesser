package solver

import (
	"math"
	"slices"
	"testing"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

func TestKeepPartialAlternatives(t *testing.T) {
	fr := geo.NewFrame(center)
	guess := func(id uint32, x, score float64) Guess {
		return Guess{Spot: fr.LatLon(x, 0), Score: score, Matches: []Match{{Hex: id}}}
	}
	a := Answer{Guess: guess(1, 0, 40), Others: []Guess{guess(2, 2000, 39), guess(2, 3000, 38), guess(3, 4000, 37), guess(4, 5000, 36)}}
	a.Others[2].Interpolated = true
	a.Others[3].Matches = append(a.Others[3].Matches, Match{Hex: 5})
	extra := []Guess{guess(1, 100, 39.5), guess(1, 110, 39), guess(1, -100, 38), guess(1, -200, 37)}
	got := a.keepPartials(extra)
	if got.Spot != a.Spot || len(got.Others) != 4 || got.Others[0].Spot != extra[0].Spot || got.Others[1].Spot != a.Others[0].Spot || !got.Others[2].Interpolated || got.Others[3].Flights() != 2 || a.Others[1].Score != 38 {
		t.Fatalf("lost a distinct rival or mutated original answer: %+v", got)
	}
	a.Others = nil
	got = a.keepPartials(extra)
	if len(got.Others) != 2 || got.Others[1].Spot != extra[2].Spot {
		t.Fatalf("duplicate or excess alternatives: %+v", got)
	}
}

func TestPartialRefinement(t *testing.T) {
	tracks := []flights.Track{leg(1, 1300, 0, 0, 75, 60)}
	rec := Recording{Clip: heardAt(tracks, center)}
	rec.measure()
	r := rec.fine
	s := search{start: r.hum.Start, frames: len(r.hum.Frames), terrain: geo.FlatTerrain(), detectHum: leastDetect, detectTone: leastDetect}
	s.fly(tracks[0], sound.Paths(tracks[0].Points)[0], rec.Clip, still)
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	start := geo.NewFrame(center).LatLon(100, 0)
	score, matches := s.judge(r, start, &b)
	a := Answer{Guess: s.guess(r, start, score, matches, &b), Slack: 3}
	got := rec.partialAlternatives(a, tracks, s.terrain, still)
	if got.Spot != start || !slices.ContainsFunc(got.Others, func(g Guess) bool { return geo.Distance(center, g.Spot) < 50 }) {
		t.Fatalf("did not recover nearby peak: %+v", got)
	}
	for _, g := range got.Others {
		if math.Abs(g.Clock) > a.Slack || g.Score > a.Score || g.Matches[0].Hex != 1 {
			t.Fatalf("invalid alternative: %+v", g)
		}
	}
}

func TestLocalFitsKeepClockAndMirrorCoverage(t *testing.T) {
	fr := geo.NewFrame(center)
	flight := []Match{{Hex: 1}}
	at := func(x, clock, score float64) Guess {
		return Guess{Spot: fr.LatLon(x, 0), Clock: clock, Score: score, Matches: flight}
	}
	mirror := at(2000, 0, 38)
	clock := at(220, 3, 39)
	a := Answer{Guess: at(0, 0, 40), Others: []Guess{clock, mirror, at(-220, -3, 37), at(1200, 0, 36)}}
	got := a.keepPartials([]Guess{at(90, 1, 39), at(-90, -1, 38)})
	if len(got.Others) != 4 || got.Others[0].Spot != clock.Spot || got.Others[2].Spot != mirror.Spot || got.Others[3].Spot != a.Others[3].Spot {
		t.Fatalf("lost pass coverage: %+v", got)
	}
}
