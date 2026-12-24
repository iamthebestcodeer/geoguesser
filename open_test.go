package main

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/audio"

	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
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
		"20240408_180900.WAV":                       local("2024-04-08 18:09:00"),
		"Recording 2026-12-23 at 14.05.33.m4a":      local("2026-12-23 14:05:33"),
		"PXL_20261223_190533123.mp4":                time.Date(2026, 12, 23, 19, 5, 33, 0, time.UTC),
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

// A file whose time is stated 80 seconds wrong is placed, and its time found.
func TestOpenRecording(t *testing.T) {
	store := traffic(t)
	a := newApp(store)
	a.terrain = geo.FlatTerrain()
	tt := start(t, a)
	defer func(d time.Duration) { game.Length = d }(game.Length)
	game.Length = 4 * time.Minute // for more aircraft: the time has to be found as well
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
	stated := time.Unix(int64(at)+80, 0)
	a.when.Set(stated)
	a.seconds.Set(float64(stated.Second()))
	tt.Frame()
	shoot(t, tt, "when")
	if err := tt.Click("Find where"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the solver", func() bool { return a.solving.Peek() == 1 })
	if a.failure != nil {
		t.Fatal(a.failure)
	}
	if d := geo.Distance(a.answer.Spot, r.Spot); d > 300 {
		t.Errorf("%.0f m off, score %.1f with %d rivals", d, a.answer.Score, len(a.answer.Rivals()))
	}
	if off := a.round.Clip.Start - at; math.Abs(off) > 2 {
		t.Errorf("the time came out %.1f s off", off)
	}
	shoot(t, tt, "opened")
}

// Where several places fit as well, all of them are shown.
func TestRivalsShown(t *testing.T) {
	store := traffic(t)
	a := newApp(store)
	a.terrain = geo.FlatTerrain()
	tt := start(t, a)
	r := testRound(store, float64(time.Now().Unix())-100)
	r.Known = false
	go a.open(r)
	waitFor(t, tt, "the solver", func() bool { return a.solving.Peek() == 1 })
	place := func(lat, lon, score float64) solver.Guess {
		return solver.Guess{Spot: geo.LatLon{Lat: lat, Lon: lon}, Score: score, Clear: 40, Matches: []solver.Match{{Hex: 1, Name: "N1"}, {Hex: 2, Name: "N2"}}}
	}
	a.answer = solver.Answer{Guess: place(40.6, -74.3, 80), Others: []solver.Guess{place(40.9, -73.9, 76), place(41, -74, 30)}, Slack: 120}
	a.failure = nil
	a.camera.Set(frameAll([]geo.LatLon{a.answer.Spot, a.answer.Others[0].Spot}))
	a.changed()
	tt.Frame()
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"It could be any of these 2 places", "1. Fits best", "2. Fits 95% as well"} {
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
	a.camera.Set(frameAll([]geo.LatLon{a.answer.Spot, a.answer.Others[0].Spot}))
	shoot(t, tt, "rivals")
}
