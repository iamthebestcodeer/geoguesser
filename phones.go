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
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
	"geoguesser/internal/weather"
)

// phoneBench locates the phone recordings of single aircraft made near
// Livermore, California, by Praveen Pathak (CC BY 4.0,
// zenodo.org/records/24075029), on the day that most are from. As in the
// benchmark that Dopplergeist publishes, the search is over a box of 35 by 33 km
// with the day's flights from the archive. Nothing was fitted to these.
func phoneBench(args []string) error {
	fs := flag.NewFlagSet("phones", flag.ExitOnError)
	data := fs.String("data", "", "folder with final_results_40_cases.csv, and the recordings in wav")
	slack := fs.Float64("slack", 0, "seconds that the time may be off, for the solver to work out")
	late := fs.Float64("late", 0, "seconds to state the time wrong by")
	day := fs.String("day", "2026-05-17", "day to use")
	all := fs.Bool("all", false, "list the other places too")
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
	wx, err := weather.Fetch(ctx, from, from.Add(24*time.Hour))
	if err != nil {
		return err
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
		tracks, err := flights.Archive(ctx, dir, clip.Start-*slack-solver.Before, clip.Start+clip.Duration()+*slack+15, nil)
		if err != nil {
			return err
		}
		a, err := solvePhone(ctx, clip, *slack, tracks, terrain, wx)
		if err != nil {
			fmt.Printf("%-11s %v\n", name, err)
			continue
		}
		reg, _, _ := strings.Cut(name, "_")
		near := geo.Distance(a.Spot, spot)
		for _, g := range a.Others {
			near = min(near, geo.Distance(g.Spot, spot))
		}
		right := slices.ContainsFunc(a.Matches, func(m solver.Match) bool { return strings.EqualFold(m.Name, reg) })
		fmt.Printf("%-11s %6.0f m off, any listed %5.0f m, right aircraft %-5v doubtful %-5v score %.1f clear %.1f in %s:", name, geo.Distance(a.Spot, spot), near, right, a.Doubtful(), a.Score, a.Clear, a.Took.Round(100*time.Millisecond))
		for _, m := range a.Matches {
			fmt.Printf(" %s %.0f Hz (%.1f) from %.1f km", m.Name, m.Pitch, m.Score, m.Near/1000)
		}
		fmt.Println()
		for i := 0; *all && i < len(a.Others); i++ {
			g := a.Others[i]
			fmt.Printf("            %6.0f m off, score %.1f: %s %.0f Hz from %.1f km\n", geo.Distance(g.Spot, spot), g.Score, g.Matches[0].Name, g.Matches[0].Pitch, g.Matches[0].Near/1000)
		}
	}
	return nil
}

func solvePhone(ctx context.Context, clip sound.Clip, slack float64, tracks []flights.Track, terrain *geo.Terrain, wx *weather.Weather) (solver.Answer, error) {
	if slack > solver.Sure {
		return solver.SolveWide(ctx, clip, slack, tracks, geo.Region, terrain, wx.Air, wx.Air, nil)
	}
	return solver.Solve(ctx, clip, slack, tracks, terrain, wx.Air, nil)
}
