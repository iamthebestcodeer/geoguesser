package main

import (
	"context"
	"log"
	"slices"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
)

// finder looks for where a round was recorded. The window knows the solver only
// as one, so that it can be tested without. The tracks are better ones than the
// round had, or none.
type finder func(ctx context.Context, r game.Round, sky places, progress func(float64)) (solver.Answer, []flights.Track, error)

// places carries the ground, air and any measurements already made.
type places struct {
	terrain   *geo.Terrain
	air       solver.AirAt
	recording *solver.Recording
}

// find asks the solver, with the search that suits the round. With rough tracks it
// finds out which aircraft it can have been, and gets the exact tracks of only those.
func find(ctx context.Context, r game.Round, sky places, progress func(float64)) (a solver.Answer, better []flights.Track, err error) {
	rec := sky.recording
	if rec == nil {
		rec = &solver.Recording{Clip: r.Clip}
	}
	var fetch solver.TrackLookup
	if r.Exact != nil {
		fetch = func(ids []uint32) ([]flights.Track, []flights.Track, error) {
			exact, err := r.Exact(ctx, ids, nil)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("the answer rests on rough tracks: %v", err)
				}
				return nil, nil, ctx.Err()
			}
			if len(exact) == 0 {
				return nil, nil, nil
			}
			if better == nil {
				better = slices.Clone(r.Tracks)
			}
			for i, t := range better {
				if k := slices.IndexFunc(exact, func(e flights.Track) bool { return e.Hex == t.Hex }); k >= 0 {
					better[i] = exact[k]
				}
			}
			return better, exact, nil
		}
	}
	if !r.World {
		a, err = rec.SolveRough(ctx, r.Slack, r.Tracks, fetch, sky.terrain, sky.air, progress)
		return a, better, err
	}
	// The weather of everywhere is only fetched for the few places left.
	// The initial atmosphere depends only on the day. All flights in
	// the same day can share the same immutable integrals.
	var days [367]*sound.Air
	seasonal := func(_ geo.LatLon, t float64) *sound.Air {
		at := time.Unix(int64(t), 0)
		i := at.YearDay()
		if days[i] == nil {
			days[i] = sound.UsualAir(at)
		}
		return days[i]
	}
	a, err = rec.SolveWide(ctx, r.Slack, r.Tracks, geo.World, sky.terrain, seasonal, sky.air, progress)
	if err == nil && fetch != nil {
		if _, _, err = fetch(a.Heard()); err == nil && better != nil {
			a, err = rec.Sharpen(ctx, a, better, sky.terrain, sky.air, func(float64) {})
		}
	}
	return a, better, err
}
