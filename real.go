package main

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/weather"
)

// recorded is a real recording whose spot has been published. Only the distance
// to it is reported.
type recorded struct {
	name, dir string
	region    geo.Box
	spot      geo.LatLon
	start     float64 // unix time of the file's first sample, by the recorder's clock
	from, to  float64 // the part to use, seconds into the file
}

var (
	oysterBay = geo.LatLon{Lat: 40.8767282, Lon: -73.5264340}
	texas     = geo.Box{South: 28.9, West: -99.9, North: 32.0, East: -96.2}
)

// The first are parts of an hour from a harbor camera, on 8 September 2026:
// youtu.be/4CxVxuMVkMc. The spot is the one shown at 25:20 of
// youtu.be/UytYrhYLOKI.
//
// The others are hours of recorders left out for the eclipse of 8 April 2024 by
// volunteers of Eclipse Soundscapes (CC BY 4.0), who published where they stood:
// zenodo.org/records/22051591 and 21773341. Their clocks are off by some
// seconds to minutes. The solver was not made with these.
var recordings = []recorded{
	{"first flyover", "colsto", geo.Region, oysterBay, 1788898649.75, 1235, 1325},
	{"second flyover", "colsto", geo.Region, oysterBay, 1788898649.75, 2060, 2260},
	{"third flyover", "colsto", geo.Region, oysterBay, 1788898649.75, 2990, 3140},
	{"second to third", "colsto", geo.Region, oysterBay, 1788898649.75, 2060, 3140},
	{"the whole hour", "colsto", geo.Region, oysterBay, 1788898649.75, 5, 3600},
	{"eclipse 172", "172", texas, geo.LatLon{Lat: 29.860051, Lon: -98.4833}, 1712599740, 0, 3600},
	{"eclipse 435", "435", texas, geo.LatLon{Lat: 30.465684, Lon: -97.639366}, 1712546593, 0, 3600},
}

func realBench(args []string) error {
	fs := flag.NewFlagSet("real", flag.ExitOnError)
	data := fs.String("data", "", "folder of the recordings, each as NAME/clip.wav")
	clock := fs.Bool("clock", false, "look for when each recording fits its known spot best")
	slack := fs.Float64("slack", 0, "seconds that the time may be off, for the solver to work out")
	late := fs.Float64("late", 0, "seconds to state the time wrong by")
	world := fs.Bool("world", false, "search the whole world, and not only where the recording is known to be from")
	only := fs.Int("only", 0, "number of the one recording to use, from 1")
	fs.Parse(args)
	dir, err := flights.DefaultDir()
	if err != nil {
		return err
	}
	ctx := context.Background()
	for i, r := range recordings {
		if *only != 0 && *only != i+1 {
			continue
		}
		geo.Region = r.region
		terrain, err := geo.LoadTerrain(ctx, dir)
		if err != nil {
			return err
		}
		clip, err := decode(filepath.Join(*data, r.dir, "clip.wav"))
		if err != nil {
			return err
		}
		clip.Samples = clip.Samples[min(len(clip.Samples), int(r.from)*clip.Rate):min(len(clip.Samples), int(r.to)*clip.Rate)]
		clip.Start = r.start + r.from + *late
		at := time.Unix(int64(clip.Start), 0)
		wx, err := weather.Fetch(ctx, at.Add(-time.Hour), at.Add(3*time.Hour))
		if err != nil {
			return err
		}
		room := max(*slack, 700)
		tracks, err := flights.Archive(ctx, dir, clip.Start-room-solver.Before, clip.Start+clip.Duration()+room+15, nil)
		if err != nil {
			return err
		}
		rough, air, area := solver.AirAt(wx.Air), solver.AirAt(wx.Air), geo.Region
		if *world {
			area = geo.World
			at := time.Unix(int64(clip.Start), 0)
			if tracks, err = flights.ArchiveWorld(ctx, dir, clip.Start-*slack-solver.Before, clip.Start+clip.Duration()+*slack+15, nil); err != nil {
				return err
			}
			rough, air = (*weather.Weather)(nil).Air, weather.NewWorld(ctx, at.Add(-time.Hour), at.Add(3*time.Hour)).Air
			fmt.Printf("%d aircraft\n", len(tracks))
		}
		if *clock {
			fmt.Println(r.name)
			for _, f := range solver.Clock(clip, tracks, r.spot, terrain, wx.Air, 150) {
				fmt.Printf("  %-8s %-5s score %5.1f at %5.1f Hz (lone tone: %v), clock %+.1f s, %.1f km away\n", f.Name, f.Type, f.Score, f.Pitch, f.Tone, f.Shift, f.Near/1000)
			}
			continue
		}
		solve := func() (solver.Answer, error) {
			if *slack > solver.Sure || *world {
				return solver.SolveWide(ctx, clip, *slack, tracks, area, terrain, rough, air, nil)
			}
			return solver.Solve(ctx, clip, *slack, tracks, terrain, wx.Air, nil)
		}
		a, err := solve()
		if err != nil {
			fmt.Printf("%s: %v\n", r.name, err)
			continue
		}
		fmt.Printf("%s: %.0f m off, clock %+.2f s, score %.1f, clear %.1f, doubtful %v in %s", r.name, geo.Distance(a.Spot, r.spot), a.Clock, a.Score, a.Clear, a.Doubtful(), a.Took.Round(time.Millisecond))
		for _, m := range a.Matches {
			fmt.Printf(", %s at %.0f Hz (%.1f)", m.Name, m.Pitch, m.Score)
		}
		fmt.Println()
		for _, g := range a.Others {
			fmt.Printf("    other: %.0f m off, clock %+.2f s, score %.1f\n", geo.Distance(g.Spot, r.spot), g.Clock, g.Score)
		}
	}
	return nil
}

func cmpFloat(a, b float64) int {
	if a < b {
		return -1
	}
	return 1
}
