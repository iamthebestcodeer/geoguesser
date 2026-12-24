package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/weather"
)

// phoneBench locates the phone recordings of single aircraft made near
// Livermore, California, by Praveen Pathak (CC BY 4.0,
// zenodo.org/records/24075029), on the day that most are from. As in the
// benchmark that Dopplergeist publishes, the search is over a box of 35 by 33 km
// with the day's flights from the archive.
func phoneBench(args []string) error {
	fs := flag.NewFlagSet("phones", flag.ExitOnError)
	data := fs.String("data", "", "folder with final_results_40_cases.csv, and the recordings in wav")
	slack := fs.Float64("slack", 0, "seconds that the time may be off, for the solver to work out")
	late := fs.Float64("late", 0, "seconds to state the time wrong by")
	day := fs.String("day", "2026-05-17", "day to use")
	all := fs.Bool("all", false, "list the other places too")
	useWeather := fs.Bool("weather", true, "use historical weather instead of seasonal air")
	quick := fs.Bool("quick", false, "rule out most aircraft by rough positions first, as the app does")
	only := fs.String("only", "", "part of the name of the ones to use")
	fs.Parse(args)
	geo.Region = geo.Box{South: 37.55, West: -122.00, North: 37.85, East: -121.60}
	ctx := context.Background()
	dir, err := flights.DefaultDir()
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(*data, "final_results_40_cases.csv"))
	if err != nil {
		return err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return err
	}
	field := func(row []string, name string) string { return row[slices.Index(rows[0], name)] }
	terrain, err := geo.LoadTerrain(ctx, dir)
	if err != nil {
		return err
	}
	from, err := time.Parse(time.DateOnly, *day)
	if err != nil {
		return err
	}
	var wx *weather.Weather
	if *useWeather {
		wx, err = weather.Fetch(ctx, from, from.Add(24*time.Hour))
		if err != nil {
			return err
		}
	}
	for _, row := range rows[1:] {
		name := field(row, "case")
		start, err := time.Parse(time.RFC3339, field(row, "audio_start_utc"))
		if err != nil {
			return err
		}
		if start.Format(time.DateOnly) != *day || !strings.Contains(name, *only) {
			continue
		}
		lat, _ := strconv.ParseFloat(field(row, "observer_lat"), 64)
		lon, _ := strconv.ParseFloat(field(row, "observer_lon"), 64)
		spot := geo.LatLon{Lat: lat, Lon: lon}
		clip, err := openAudio(ctx, filepath.Join(*data, "wav", field(row, "audio_file")))
		if err != nil {
			return err
		}
		clip.Start = float64(start.UnixMilli())/1000 + *late
		round := game.Round{Clip: clip, Slack: *slack}
		from, to := clip.Start-*slack-solver.Before, clip.Start+clip.Duration()+*slack+15
		if *quick {
			round.Tracks, round.Exact, err = flights.Quick(ctx, dir, false, from, to, nil)
		} else {
			round.Tracks, err = flights.Archive(ctx, dir, from, to, nil)
		}
		if err != nil {
			return err
		}
		a, _, err := find(ctx, round, places{terrain: terrain, air: wx.Air}, func(float64) {})
		if err != nil {
			fmt.Printf("%-11s %v\n", name, err)
			continue
		}
		reg, _, _ := strings.Cut(name, "_")
		near := geo.Distance(a.Spot, spot)
		for _, g := range a.Others {
			near = min(near, geo.Distance(g.Spot, spot))
		}
		right := strings.EqualFold(a.Matches[0].Name, reg)
		fmt.Printf("%-11s %6.0f m off, any listed %5.0f m, first call sign matches %-5v doubtful %-5v score %.1f clear %.1f in %s:", name, geo.Distance(a.Spot, spot), near, right, a.Doubtful(), a.Score, a.Clear, a.Took.Round(100*time.Millisecond))
		for _, m := range a.Matches {
			fmt.Printf(" %s [%06x] %.0f Hz (%.1f) from %.1f km", m.Name, m.Hex, m.Pitch, m.Score, m.Near/1000)
		}
		fmt.Println()
		for i := 0; *all && i < len(a.Others); i++ {
			g := a.Others[i]
			fmt.Printf("            %6.0f m off, score %.1f: %s [%06x] %.0f Hz from %.1f km, clock %+.2fs, interpolated %t\n", geo.Distance(g.Spot, spot), g.Score, g.Matches[0].Name, g.Matches[0].Hex, g.Matches[0].Pitch, g.Matches[0].Near/1000, g.Clock, g.Interpolated)
		}
	}
	return nil
}
