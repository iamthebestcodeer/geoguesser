package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/audio"

	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
	"geoguesser/internal/weather"
)

// lastRecording is what is kept beside the sound of the latest recording. Where
// it was made is not.
type lastRecording struct {
	Start      float64 // unix time of the first sample
	Microphone string
}

func lastDir(dir string) string { return filepath.Join(dir, "last-recording") }

// saveLast keeps a recording, on this computer only and in place of the one
// before, so that a miss can be looked into.
func saveLast(dir string, clip sound.Clip, microphone string) error {
	dir = lastDir(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "new-*.wav") // only the user can read it
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails once renamed
	w := bufio.NewWriter(f)
	err = errors.Join(audio.NewSound(clip.Rate, 1, clip.Samples).WriteWAV(w), w.Flush(), f.Close())
	if err != nil {
		return err
	}
	about, err := json.Marshal(lastRecording{clip.Start, microphone})
	if err != nil {
		return err
	}
	return errors.Join(os.Rename(f.Name(), filepath.Join(dir, "clip.wav")), os.WriteFile(filepath.Join(dir, "clip.json"), about, 0o600))
}

func loadLast(dir string) (sound.Clip, lastRecording, error) {
	var about lastRecording
	b, err := os.ReadFile(filepath.Join(lastDir(dir), "clip.json"))
	if err != nil {
		return sound.Clip{}, about, err
	}
	if err := json.Unmarshal(b, &about); err != nil {
		return sound.Clip{}, about, err
	}
	clip, err := decode(filepath.Join(lastDir(dir), "clip.wav"))
	clip.Start = about.Start
	return clip, about, err
}

// last looks into the latest recording made in the app. It has to be told where
// that was, and says only how far off the solver is.
func last(args []string) error {
	fs := flag.NewFlagSet("last", flag.ExitOnError)
	lat, lon := fs.Float64("lat", 0, "latitude of where it was recorded"), fs.Float64("lon", 0, "longitude")
	fs.Parse(args)
	at := geo.LatLon{Lat: *lat, Lon: *lon}
	if !geo.Region.Contains(at) {
		return errors.New("say where it was recorded with -lat and -lon, inside the region")
	}
	store, dir, err := openStore()
	if err != nil {
		return err
	}
	clip, about, err := loadLast(dir)
	if err != nil {
		return err
	}
	terrain, err := geo.LoadTerrain(context.Background(), dir)
	if err != nil {
		return err
	}
	end := clip.Start + clip.Duration()
	wx, err := weather.Fetch(context.Background(), time.Unix(int64(clip.Start), 0), time.Unix(int64(end)+7200, 0))
	if err != nil {
		return err
	}
	tracks := store.Between(clip.Start-solver.Before, end+15)
	fmt.Printf("%.0f s from %s with %s, %d aircraft\n", clip.Duration(), time.Unix(int64(clip.Start), 0).Format(time.DateTime), about.Microphone, len(tracks))
	spec := sound.Analyze(clip)
	for _, p := range passing(planesOf(tracks), at, terrain, wx.Air(at, clip.Start), spec.Ridge(sound.Hum, 0), spec.Ridge(sound.Tone, 0)) {
		fmt.Printf("  %s %-8s %-5s %-10s %6s away, match %.1f: %s\n", clock(p.when), p.name, p.kind, p.sort, distance(p.near), p.score, verdict(p.score))
	}
	a, err := solver.Solve(context.Background(), clip, 0, tracks, terrain, wx.Air, nil)
	if err != nil {
		return err
	}
	fmt.Printf("solver: %.0f m off, score %.1f, clear %.1f, doubtful %v\n", geo.Distance(a.Spot, at), a.Score, a.Clear, a.Doubtful())
	return nil
}
