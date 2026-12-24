package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/audio"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
	"geoguesser/internal/weather"
)

// recorded is a real recording whose spot its author has published. Cases are
// built in, and only the distance to the known spot is reported: this checks
// the solver and is no way to have it place other people's recordings.
type recorded struct {
	name, dir string
	spot      geo.LatLon
	start     float64 // unix time of the file's first sample
	from, to  float64 // the part to use, seconds into the file
}

var oysterBay = geo.LatLon{Lat: 40.8767282, Lon: -73.5264340}

// colsto's hour from a harbor camera, on 8 September 2026: youtu.be/4CxVxuMVkMc.
// The spot is the one shown at 25:20 of youtu.be/UytYrhYLOKI.
var recordings = []recorded{
	{"first flyover", "colsto", oysterBay, 0, 1235, 1325},
	{"second flyover", "colsto", oysterBay, 0, 2060, 2260},
	{"third flyover", "colsto", oysterBay, 0, 2990, 3140},
	{"second to third", "colsto", oysterBay, 0, 2060, 3140},
	{"the whole hour", "colsto", oysterBay, 0, 5, 3600},
}

func realBench(args []string) error {
	fs := flag.NewFlagSet("real", flag.ExitOnError)
	data := fs.String("data", "", "folder of the prepared recordings and flights")
	clock := fs.Bool("clock", false, "look for when each recording fits its known spot best")
	base := fs.Float64("start", 0, "unix time to assume the file started")
	only := fs.Int("only", 0, "number of the one recording to use, from 1")
	fs.Parse(args)
	dir, err := flights.DefaultDir()
	if err != nil {
		return err
	}
	terrain, err := geo.LoadTerrain(context.Background(), dir)
	if err != nil {
		return err
	}
	file, err := readWAV(filepath.Join(*data, "colsto", "clip.wav"))
	if err != nil {
		return err
	}
	all, err := readFlights(filepath.Join(*data, "colsto", "flights.jsonl"))
	if err != nil {
		return err
	}
	day := time.Unix(int64(*base), 0)
	wx, err := weather.Fetch(context.Background(), day, day.Add(3*time.Hour))
	if err != nil {
		return err
	}
	for i, r := range recordings {
		if *only != 0 && *only != i+1 {
			continue
		}
		clip := sound.Clip{Rate: file.Rate, Samples: file.Samples[int(r.from)*file.Rate : int(r.to)*file.Rate]}
		clip.Start = *base + r.from
		if *clock {
			fmt.Println(r.name)
			for _, f := range solver.Clock(clip, between(all, clip.Start-700, clip.Start+900), r.spot, terrain, wx.Air, 600) {
				fmt.Printf("  %-8s %-5s score %5.1f at %5.1f Hz (lone tone: %v), file starting %+.1f s, %.1f km away\n", f.Name, f.Type, f.Score, f.Pitch, f.Tone, f.Shift, f.Near/1000)
			}
			continue
		}
		a, err := solver.Solve(context.Background(), clip, between(all, clip.Start-solver.Before, clip.Start+clip.Duration()+15), terrain, wx.Air, nil)
		if err != nil {
			fmt.Printf("%s: %v\n", r.name, err)
			continue
		}
		fmt.Printf("%s: %.0f m off, score %.1f, clear %.1f in %s", r.name, geo.Distance(a.Spot, r.spot), a.Score, a.Clear, a.Took.Round(time.Millisecond))
		for _, m := range a.Matches {
			fmt.Printf(", %s at %.0f Hz (%.1f)", m.Name, m.Pitch, m.Score)
		}
		fmt.Println()
		for _, g := range a.Others {
			fmt.Printf("    other: %.0f m off, score %.1f\n", geo.Distance(g.Spot, r.spot), g.Score)
		}
	}
	return nil
}

func readWAV(name string) (sound.Clip, error) {
	f, err := os.Open(name)
	if err != nil {
		return sound.Clip{}, err
	}
	defer f.Close()
	d, _, err := audio.NewDecoder(f)
	if err != nil {
		return sound.Clip{}, err
	}
	if d.Channels() != 1 {
		return sound.Clip{}, errors.New("want a mono file")
	}
	c := sound.Clip{Rate: d.SampleRate()}
	buf := make([]float32, 1<<16)
	for {
		n, err := d.Read(buf)
		c.Samples = append(c.Samples, buf[:n]...)
		if err != nil || n == 0 {
			return c, nil
		}
	}
}

// readFlights reads one aircraft per line: its points are time, latitude,
// longitude, pressure altitude, GPS altitude, speed, course and climb, in the
// units transponders send.
func readFlights(name string) ([]flights.Track, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []flights.Track
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		var a struct {
			Hex, T, R string
			Pts       [][8]*float64
		}
		if err := json.Unmarshal(sc.Bytes(), &a); err != nil {
			return nil, err
		}
		hex, err := strconv.ParseUint(a.Hex, 16, 32)
		if err != nil {
			continue // not a real address
		}
		t := flights.Track{Hex: uint32(hex), Meta: flights.Meta{Type: a.T, Callsign: a.R}}
		var offs []float64
		for _, p := range a.Pts {
			if p[3] != nil && p[4] != nil {
				offs = append(offs, *p[4]-*p[3])
			}
		}
		slices.Sort(offs)
		off := 0.0
		if len(offs) > 0 {
			off = offs[len(offs)/2]
		}
		for _, p := range a.Pts {
			var alt float64
			if p[4] != nil {
				alt = *p[4]
			} else {
				alt = *p[3] + off
			}
			sin, cos := math.Sincos(*p[6] * math.Pi / 180)
			v := *p[5] * 0.514444
			t.Points = append(t.Points, flights.Point{T: *p[0], Lat: *p[1], Lon: *p[2], Alt: float32(alt*0.3048 + 33),
				VE: float32(v * sin), VN: float32(v * cos), VU: float32(*p[7] * 0.3048 / 60)})
		}
		out = append(out, t)
	}
	return out, sc.Err()
}

func between(all []flights.Track, a, b float64) []flights.Track {
	var out []flights.Track
	for _, t := range all {
		i, _ := slices.BinarySearchFunc(t.Points, a, func(p flights.Point, t float64) int { return cmpFloat(p.T, t) })
		j, _ := slices.BinarySearchFunc(t.Points, b, func(p flights.Point, t float64) int { return cmpFloat(p.T, t) })
		if j > i {
			out = append(out, flights.Track{Hex: t.Hex, Meta: t.Meta, Points: t.Points[i:j]})
		}
	}
	return out
}

func cmpFloat(a, b float64) int {
	if a < b {
		return -1
	}
	return 1
}
