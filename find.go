package main

import (
	"context"

	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/weather"
)

// finder looks for where a round was recorded. The window knows the solver only
// as one, so that it can be tested without.
type finder func(ctx context.Context, r game.Round, sky places, progress func(float64)) (solver.Answer, error)

// places is the ground and the air that a search needs.
type places struct {
	terrain *geo.Terrain
	air     solver.AirAt
}

// find asks the solver, with the search that suits the round.
func find(ctx context.Context, r game.Round, sky places, progress func(float64)) (solver.Answer, error) {
	switch {
	case r.World:
		// The weather of everywhere is only fetched for the few places left.
		return solver.SolveWide(ctx, r.Clip, r.Slack, r.Tracks, geo.World, sky.terrain, (*weather.Weather)(nil).Air, sky.air, progress)
	case r.Slack > solver.Sure:
		return solver.SolveWide(ctx, r.Clip, r.Slack, r.Tracks, geo.Region, sky.terrain, sky.air, sky.air, progress)
	}
	return solver.Solve(ctx, r.Clip, r.Slack, r.Tracks, sky.terrain, sky.air, progress)
}
