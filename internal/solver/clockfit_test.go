package solver

import (
	"testing"

	"geoguesser/internal/geo"
)

func TestClockFitKeepsOriginalPenalty(t *testing.T) {
	first := Guess{Spot: center, Score: 30, sustained: 25, Matches: []Match{{Hex: 1, Score: 35}}}
	rival := Guess{Spot: geo.NewFrame(center).LatLon(2500, 0), Score: 29.5, sustained: 25, Matches: []Match{{Hex: 2, Score: 37}}}
	a := Answer{Guess: first, all: []Guess{first, rival}, Slack: 4}
	for _, tc := range []struct {
		name                         string
		clock, gain, sustained, want float64
	}{
		{"improved rival", 2.5, 2, 25, 31.5},
		{"opposite direction", -4, 2, 25, 31.5},
		{"unchanged time", 0, 2, 25, 0},
		{"outside slack", 4.25, 2, 25, 0},
		{"noise", 1, 1, 25, 0},
		{"brief match", 1, 4, 21, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			moved := rival
			moved.Clock, moved.sustained = tc.clock, tc.sustained
			moved.Matches = []Match{{Hex: 2, Score: 37 + tc.gain}}
			got := a.bestClockFit([]Guess{first, moved})
			if got.Score != tc.want {
				t.Fatalf("score %g, want %g", got.Score, tc.want)
			}
		})
	}
}
