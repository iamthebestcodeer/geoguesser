package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/weather"
)

// bench has the solver place simulated recordings. So as not to flatter it, the
// solver gets worse flight data than the recordings were made from: every other
// report, positions off by some metres, a clock that is off, and it knows
// the weather only roughly.
func bench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	n := fs.Int("n", 8, "rounds per level")
	seed := fs.Uint64("seed", 1, "random seed")
	indoors := fs.Bool("indoors", false, "measure recordings made in a home instead")
	fs.Float64Var(&game.IndoorNoise, "noise", game.IndoorNoise, "how loud that home is, against the aircraft")
	fs.DurationVar(&game.Length, "length", game.Length, "how long the recordings are")
	slack := fs.Float64("slack", 0, "seconds that the solver is told the time may be off by, as it then is")
	day := fs.String("day", "", "take the flights of this day, such as 2026-09-08, from noon to midnight UTC, not the last hours'")
	fs.Parse(args)
	levels := []game.Level{game.Easy, game.Normal, game.Hard}
	if *indoors {
		levels = []game.Level{game.Indoors}
	}
	ctx := context.Background()
	var store game.Source
	dir, err := flights.DefaultDir()
	if *day != "" {
		var noon time.Time
		if noon, err = time.Parse(time.DateOnly, *day); err != nil {
			return err
		}
		noon = noon.Add(12 * time.Hour)
		var d past
		d.tracks, err = flights.Archive(ctx, dir, float64(noon.Unix()), float64(noon.Unix()+12*3600-1), nil)
		d.from, d.to = noon, noon.Add(12*time.Hour)
		store = d
	} else {
		store, dir, err = openStore()
	}
	if err != nil {
		return err
	}
	terrain, err := geo.LoadTerrain(ctx, dir)
	if err != nil {
		return err
	}
	from, to := store.Span()
	wx, err := weather.Fetch(ctx, from, to.Add(2*time.Hour))
	if err != nil {
		return err
	}
	fmt.Printf("window %s\n", to.Sub(from).Round(time.Second))
	for _, level := range levels {
		var errs []float64
		within := map[float64]int{}
		runnerUp := 0
		var took time.Duration
		for i := range *n {
			rng := rand.New(rand.NewPCG(*seed, uint64(level)<<32|uint64(i)))
			r, err := game.New(store, terrain, wx.Air, level, rng)
			if err != nil {
				return err
			}
			var a solver.Answer
			if *slack > 0 {
				clip := r.Clip
				clip.Start += (2*rng.Float64() - 1) * *slack
				tracks := store.Between(clip.Start-*slack-solver.Before, clip.Start+clip.Duration()+*slack+15)
				tracks = worsen(tracks, rng)
				if *slack > solver.Sure {
					a, err = solver.SolveWide(ctx, clip, *slack, tracks, geo.Region, terrain, wx.Air, wx.Air, nil)
				} else {
					a, err = solver.Solve(ctx, clip, *slack, tracks, terrain, wx.Air, nil)
				}
			} else {
				a, err = solver.Solve(ctx, r.Clip, 0, worsen(r.Tracks, rng), terrain, wx.Air, nil)
			}
			took += a.Took
			if err != nil {
				fmt.Printf("  %-6s %2d: %v\n", level, i, err)
				errs = append(errs, 1e6)
				continue
			}
			d := geo.Distance(a.Spot, r.Spot)
			errs = append(errs, d)
			for _, m := range []float64{100, 300, 1000} {
				if d <= m {
					within[m]++
				}
			}
			if d > 1000 && slices.ContainsFunc(a.Others, func(g solver.Guess) bool { return geo.Distance(g.Spot, r.Spot) < 1000 }) {
				runnerUp++
			}
			next := 0.0
			if len(a.Others) > 0 {
				next = a.Others[0].Score
			}
			said := ""
			if a.Doubtful() {
				said = ", refused"
			} else if n := len(a.Rivals()); n > 0 {
				said = fmt.Sprintf(", %d rivals", n)
				if slices.ContainsFunc(a.Rivals(), func(g solver.Guess) bool { return geo.Distance(g.Spot, r.Spot) < 1000 }) {
					said += " and right among them"
				}
			}
			fmt.Printf("  %-6s %2d: off %7.0f m  flights %d  score %5.1f, clear %5.1f, next %5.1f  %6d spots in %s%s\n",
				level, i, d, a.Flights(), a.Score, a.Clear, next, a.Tried, a.Took.Round(time.Millisecond), said)
		}
		slices.Sort(errs)
		fmt.Printf("%s: median %.0f m; within 100 m %d, 300 m %d, 1 km %d of %d; right spot was a runner-up %d; %s each\n",
			level, errs[len(errs)/2], within[100], within[300], within[1000], *n, runnerUp, (took / time.Duration(*n)).Round(time.Millisecond))
	}
	return nil
}

func worsen(in []flights.Track, rng *rand.Rand) []flights.Track {
	late := 0.4 * rng.NormFloat64()
	out := make([]flights.Track, 0, len(in))
	for _, t := range in {
		c := flights.Track{Hex: t.Hex, Meta: t.Meta}
		for i, p := range t.Points {
			if i%2 == 1 {
				continue
			}
			p.T += late
			p.Lat += rng.NormFloat64() * 8 / 111000
			p.Lon += rng.NormFloat64() * 8 / 85000
			p.Alt += float32(rng.NormFloat64() * 10)
			c.Points = append(c.Points, p)
		}
		out = append(out, c)
	}
	return out
}

// past is a day from the archive to make rounds of.
type past struct {
	tracks   []flights.Track
	from, to time.Time
}

func (d past) Span() (from, to time.Time) { return d.from, d.to }

func (d past) Between(a, b float64) []flights.Track {
	var out []flights.Track
	for _, t := range d.tracks {
		at := func(t0 float64) int {
			i, _ := slices.BinarySearchFunc(t.Points, t0, func(p flights.Point, t float64) int { return cmpFloat(p.T, t) })
			return i
		}
		if i, j := at(a), at(b); j > i {
			out = append(out, flights.Track{Hex: t.Hex, Meta: t.Meta, Points: t.Points[i:j:j]})
		}
	}
	return out
}
