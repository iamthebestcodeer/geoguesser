package main

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/audio"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
)

func TestMadeAt(t *testing.T) {
	local := func(s string) time.Time {
		at, err := time.ParseInLocation(time.DateTime, s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	for name, want := range map[string]time.Time{
		"field_2023-04-12T22-45-03.018Z.wav":        time.Date(2023, 4, 12, 22, 45, 3, 18000000, time.UTC),
		"field_2023-04-12T22-45-03-06:00.wav":       time.Date(2023, 4, 13, 4, 45, 3, 0, time.UTC),
		"20240408_180900.WAV":                       local("2024-04-08 18:09:00"),
		"Recording 2026-12-23 at 14.05.33.m4a":      local("2026-12-23 14:05:33"),
		"PXL_20261223_190533123.mp4":                time.Date(2026, 12, 23, 19, 5, 33, 123000000, time.UTC),
		"PXL_20261223_190533098.LS.mp4":             time.Date(2026, 12, 23, 19, 5, 33, 98000000, time.UTC),
		"clip-2026-12-23T19:05:33.375Z.wav":         time.Date(2026, 12, 23, 19, 5, 33, 375000000, time.UTC),
		"2026-12-23T19:05:33+02:30.wav":             time.Date(2026, 12, 23, 16, 35, 33, 0, time.UTC),
		"signal-2026-12-23-14-05-33-123.aac":        local("2026-12-23 14:05:33"),
		"AUD-20269999-WA0001 not a time 123456.ogg": {},
	} {
		got, from := madeAt(name, time.Minute)
		if want.IsZero() {
			if from == "the file's name" {
				t.Errorf("%s: read as %v", name, got)
			}
		} else if !got.Equal(want) {
			t.Errorf("%s: got %v from %s, want %v", name, got, from, want)
		}
	}
	name := filepath.Join(t.TempDir(), "voice.wav")
	if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := local("2026-12-20 10:30:00")
	os.Chtimes(name, saved, saved)
	if got, _ := madeAt(name, time.Hour); !got.Equal(saved.Add(-time.Hour)) {
		t.Errorf("from the time it was saved: %v", got)
	}
}

// A file whose time is stated 80.375 seconds wrong goes to the solver as stated, and is
// shown at the time that the solver finds.
func TestOpenRecording(t *testing.T) {
	store := traffic(t)
	a := newApp(store)
	a.terrain = geo.FlatTerrain()
	tt := start(t, a)
	at := float64(time.Now().Unix()) - 180
	r := testRound(store, at)
	name := filepath.Join(t.TempDir(), "voice.wav")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(audio.NewSound(r.Clip.Rate, 1, r.Clip.Samples).WriteWAV(f), f.Close()); err != nil {
		t.Fatal(err)
	}
	a.choose = func() (string, error) { return name, nil }
	if err := tt.Click("Open recording"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the question when", func() bool { return a.opened.Peek() != "" })
	var asked game.Round
	a.find = func(ctx context.Context, q game.Round, sky places, progress func(float64)) (solver.Answer, []flights.Track, error) {
		asked = q
		return told(r.Spot, at-q.Clip.Start)(ctx, q, sky, progress)
	}
	stated := time.Unix(int64(at)+80, 375*time.Millisecond.Nanoseconds())
	a.when.Set(stated)
	a.seconds.Set(float64(stated.Second()) + .375)
	tt.Frame()
	shoot(t, tt, "when")
	if err := tt.Click("Find where"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the solver", func() bool { return a.solving.Peek() == 1 })
	if a.failure != nil {
		t.Fatal(a.failure)
	}
	if asked.Clip.Start != at+80.375 || asked.Slack != 120 || asked.World || len(asked.Tracks) == 0 {
		t.Errorf("asked about %f give or take %.0f s, want %f and 120; %d tracks", asked.Clip.Start, asked.Slack, at+80.375, len(asked.Tracks))
	}
	if off := a.round.Clip.Start - at; math.Abs(off) > 0.01 || !tt.HasText("1:20.375 earlier than you gave") {
		t.Errorf("shown %.1f s off, texts %q", off, tt.Texts())
	}
	shoot(t, tt, "opened")
}

// Where several places fit as well, all of them are shown.
func TestRivalsShown(t *testing.T) {
	store := traffic(t)
	a := newApp(store)
	a.terrain = geo.FlatTerrain()
	tt := start(t, a)
	place := func(lat, lon, score float64) solver.Guess {
		return solver.Guess{Spot: geo.LatLon{Lat: lat, Lon: lon}, Score: score, Clear: 40, Matches: []solver.Match{{Hex: 1, Name: "N1"}, {Hex: 2, Name: "N2"}}}
	}
	a.find = func(context.Context, game.Round, places, func(float64)) (solver.Answer, []flights.Track, error) {
		return solver.Answer{Guess: place(40.6, -74.3, 80), Others: []solver.Guess{place(40.9, -73.9, 76), place(41, -74, 74), place(41.1, -74, 72), place(40.2, -74.5, 71)}, Slack: 120}, nil, nil
	}
	r := testRound(store, float64(time.Now().Unix())-100)
	r.Known = false
	go a.open(r)
	waitFor(t, tt, "the solver", func() bool { return a.solving.Peek() == 1 })
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"It could be any of these 5 places", "1. Fits best", "2. Fits 95% as well"} {
		if !strings.Contains(texts, want) {
			t.Errorf("no %q in %q", want, texts)
		}
	}
	if err := tt.Click("Show place 2"); err != nil {
		t.Fatal(err)
	}
	if a.camera.Peek().at != a.answer.Others[0].Spot {
		t.Error("the map did not go to the second place")
	}
	var copied string
	a.copy = func(text string) { copied = text }
	if err := tt.Click("Copy place 2"); err != nil {
		t.Fatal(err)
	}
	if tt.Frame(); copied != "40.90000, -73.90000" || !tt.HasText("Copied") {
		t.Errorf("copied %q", copied)
	}
	// The last one is reached by scrolling.
	place2, _ := tt.Find("Show place 2")
	tt.Scroll(place2.Center(), 0, 1000)
	tt.Frame()
	last, ok := tt.Find("Copy place 5")
	if m, _ := tt.Find("Map"); !ok || last.Y+last.H > m.Y+m.H {
		t.Errorf("place 5 is at %+v, out of sight", last)
	}
	shoot(t, tt, "rivals")
}

// A weak guess is shown as one, and a lone aircraft's as bound to the time given.
func TestWeakShown(t *testing.T) {
	store := traffic(t)
	a := newApp(store)
	a.terrain = geo.FlatTerrain()
	tt := start(t, a)
	r := testRound(store, float64(time.Now().Unix())-100)
	r.Known, r.Slack = false, 120
	a.find = func(ctx context.Context, q game.Round, sky places, progress func(float64)) (solver.Answer, []flights.Track, error) {
		ans, tracks, err := told(r.Spot, 0)(ctx, q, sky, progress)
		ans.Matches, ans.Clear = ans.Matches[:1], 5
		return ans, tracks, err
	}
	go a.open(r)
	waitFor(t, tt, "the solver", func() bool { return a.solving.Peek() == 1 })
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"only a guess", "Every 10 seconds that is off", "The solver's place"} {
		if !strings.Contains(texts, want) {
			t.Errorf("no %q in %q", want, texts)
		}
	}
	shoot(t, tt, "weak")
}

// Of a long file, the hour chosen is searched, at its own time.
func TestExcerpt(t *testing.T) {
	c := sound.Clip{Rate: 10, Start: 1000, Samples: make([]float32, 6000*10)}
	c.Samples[4500*10] = 1
	if e := excerpt(c, 4500); e.Start != 5500 || e.Duration() != 1500 || e.Samples[0] != 1 {
		t.Errorf("from the middle: start %f, %.0f s", e.Start, e.Duration())
	}
	if e := excerpt(c, 0); e.Start != 1000 || e.Duration() != maxRecord.Seconds() {
		t.Errorf("from the start: start %f, %.0f s", e.Start, e.Duration())
	}
	if e := excerpt(c, 9000); e.Duration() != minRecord.Seconds() {
		t.Errorf("past the end: %.0f s", e.Duration())
	}
}

func TestLongFileAsks(t *testing.T) {
	a := newApp(traffic(t))
	tt := start(t, a)
	a.clip = sound.Clip{Rate: 10, Samples: make([]float32, 6000*10)}
	a.when.Set(time.Now())
	a.opened.Set("long.wav")
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("Listen from minute"); ok || !tt.HasText("Only an hour is searched") {
		t.Errorf("the clearest hour is not the first choice: %q", tt.Texts())
	}
	a.hour.Set(chosenHour)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("Listen from minute"); !ok {
		t.Errorf("not asked for the hour: %q", tt.Texts())
	}
	shoot(t, tt, "long")
}

func TestRepeatedMinute(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	for _, hour := range []int{5, 6} {
		at := time.Date(2026, 11, 1, hour, 30, 42, 123000000, time.UTC).In(zone)
		if got := withSeconds(at, 42.123); !got.Equal(at) {
			t.Fatalf("changed %v to %v", at, got)
		}
		if got := withSeconds(at, 43.123); !got.Equal(at.Add(time.Second)) {
			t.Fatalf("wrong second: %v", got)
		}
	}
}
