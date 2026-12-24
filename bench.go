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
	fs.Parse(args)
	levels := []game.Level{game.Easy, game.Normal, game.Hard}
	if *indoors {
		levels = []game.Level{game.Indoors}
	}
	store, dir, err := openStore()
	if err != nil {
		return err
	}
	terrain, err := geo.LoadTerrain(context.Background(), dir)
	if err != nil {
		return err
	}
	from, to := store.Span()
	wx, err := weather.Fetch(context.Background(), from, to.Add(2*time.Hour))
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
			a, err := solver.Solve(context.Background(), r.Clip, worsen(r.Tracks, rng), terrain, wx.Air, nil)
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
			fmt.Printf("  %-6s %2d: off %7.0f m  flights %d  score %5.1f, clear %5.1f, next %5.1f  %6d spots in %s\n",
				level, i, d, len(a.Matches), a.Score, a.Clear, next, a.Tried, a.Took.Round(time.Millisecond))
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
