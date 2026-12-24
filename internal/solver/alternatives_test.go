package solver

import (
	"testing"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

func TestComparePasses(t *testing.T) {
	frame := geo.NewFrame(center)
	peak := Guess{Spot: center, Matches: []Match{{Hex: 1}}, Score: 40, Clear: 30, sustained: 25}
	rival := Guess{Spot: frame.LatLon(2000, 0), Matches: []Match{{Hex: 2}}, Score: 36, Clear: 26, sustained: 35}
	for _, tc := range []struct {
		name   string
		change func(*Guess)
		want   uint32
	}{
		{"sustained rival", func(*Guess) {}, 2},
		{"small difference", func(g *Guess) { g.sustained = 28 }, 1},
		{"weak match", func(g *Guess) { g.Clear = Weak - 1 }, 1},
		{"missing coverage", func(g *Guess) { g.sustained = 0 }, 1},
		{"outside rivals", func(g *Guess) { g.Score = 30 }, 1},
		{"same aircraft", func(g *Guess) { g.Matches = peak.Matches }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := rival
			tc.change(&g)
			a, err := conclude([]Guess{peak, g}, Answer{})
			if err != nil {
				t.Fatal(err)
			}
			got, err := a.comparePasses()
			if err != nil {
				t.Fatal(err)
			}
			if got.Matches[0].Hex != tc.want || got.Score < got.Others[0].Score || (tc.want == 2 && !got.Tied()) || (tc.want == 1 && got.Spot != center) {
				t.Fatalf("unexpected ranking: %+v", got)
			}
		})
	}
}

func TestMiddleOfHighPass(t *testing.T) {
	track := leg(1, 0, 0, 0, 90, 60)
	for i := range track.Points {
		track.Points[i].Alt = 4000
	}
	clip := heardAt([]flights.Track{track}, center)
	spec := sound.Analyze(clip)
	r := sheets{spec.Ridge(sound.Hum, 0), spec.Ridge(sound.Tone, 0)}
	s := search{start: spec.Start, frames: len(spec.Frames), terrain: geo.FlatTerrain(), detectHum: leastDetect, detectTone: leastDetect}
	s.fly(track, sound.Paths(track.Points)[0], clip, still)
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	var sides []Guess
	for _, x := range []float64{-600, 600} {
		at := geo.NewFrame(center).LatLon(x, 0)
		total, found := s.judge(r, at, &b)
		sides = append(sides, s.guess(r, at, total, found, &b))
	}
	a, err := s.finish(sides, Answer{}, r, still, &b)
	if err != nil || len(a.all) != 3 {
		t.Fatalf("missing middle: %+v, %v", a, err)
	}
	for _, g := range a.all {
		if geo.Distance(g.Spot, center) < 1 && g.Score > 0 && g.Matches[0].Hex == track.Hex {
			return
		}
	}
	t.Fatal("middle did not match the flight")
}

func TestClockAlternatives(t *testing.T) {
	tracks := []flights.Track{leg(1, 0, 0, 90, 90, 60)}
	rec := Recording{Clip: heardAt(tracks, center)}
	rec.measure()
	terrain := geo.FlatTerrain()
	s := search{start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain, detectHum: leastDetect, detectTone: leastDetect}
	s.fly(tracks[0], sound.Paths(tracks[0].Points)[0], rec.Clip, still)
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	total, all := s.judge(rec.fine, center, &b)
	a := Answer{Guess: s.guess(rec.fine, center, total, all, &b), Slack: 6}
	result := rec.passAlternatives(a, tracks, terrain, still)
	if result.Spot != center || len(result.Rivals()) != 2 {
		t.Fatalf("expected two supported clock alternatives: %+v", result)
	}
	for _, g := range result.Others {
		want := geo.NewFrame(center).LatLon(g.Clock*90, 0)
		if geo.Distance(g.Spot, want) > 1 || g.Score > a.Score || g.Matches[0].Hex != 1 {
			t.Fatalf("wrong clock alternative %+v", g)
		}
	}
	a.Slack = 1
	if len(rec.passAlternatives(a, tracks, terrain, still).Others) > 0 {
		t.Fatal("added alternatives with a known clock")
	}
}

func TestOverheadAlternativeWithoutMirrorPeak(t *testing.T) {
	track := leg(1, 0, 0, 0, 90, 60)
	for i := range track.Points {
		track.Points[i].Alt = 4000
	}
	rec := Recording{Clip: heardAt([]flights.Track{track}, center)}
	rec.measure()
	terrain := geo.FlatTerrain()
	s := search{start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain, detectHum: leastDetect, detectTone: leastDetect}
	s.fly(track, sound.Paths(track.Points)[0], rec.Clip, still)
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	at := geo.NewFrame(center).LatLon(300, 0)
	total, all := s.judge(rec.fine, at, &b)
	a := Answer{Guess: s.guess(rec.fine, at, total, all, &b)}
	got := rec.passAlternatives(a, []flights.Track{track}, terrain, still)
	if got.Spot != at || len(got.Rivals()) != 1 || geo.Distance(got.Others[0].Spot, center) > 1 || got.Others[0].Clock != 0 {
		t.Fatalf("unexpected overhead alternative %+v", got)
	}
}
