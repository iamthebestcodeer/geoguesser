package solver

import (
	"context"
	"testing"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

func TestGapHypothesis(t *testing.T) {
	track := leg(1, 650, 0, 0, 60, 60)
	rec := Recording{Clip: heardAt([]flights.Track{track}, center)}
	start, end := rec.Clip.Start, rec.Clip.Start+rec.Clip.Duration()
	track.Points = []flights.Point{track.Points[10], track.Points[50]}
	if len(sound.Paths(track.Points)) != 0 || straightGap(track, start, end) == nil {
		t.Fatal("missing pass should be a hypothesis only")
	}
	if straightGap(track, start-30, end) != nil || straightGap(track, start, end+30) != nil {
		t.Fatal("extrapolated outside the gap")
	}
	rec.measure()
	frame := geo.NewFrame(center)
	original := Guess{Spot: frame.LatLon(5000, 0), Score: 30, Clear: 25, usual: [2]float32{leastDetect, leastDetect}, Matches: []Match{{Hex: 2}}}
	rival := original
	rival.Spot = frame.LatLon(-5000, 0)
	a := Answer{Guess: original, Others: []Guess{rival}}
	result := rec.gapAlternatives(context.Background(), a, []flights.Track{track}, geo.FlatTerrain(), still)
	if result.Spot != a.Spot || result.Interpolated || result.Matches[0].Hex != 2 || len(result.Others) > 4 {
		t.Fatal("displaced the observed answer")
	}
	found := false
	for _, g := range result.Others {
		if g.Interpolated && g.Matches[0].Hex == 1 && geo.Distance(g.Spot, center) < 150 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missed the gap alternative: %+v", result.Others)
	}
	track.Points[1].VN *= -1
	if straightGap(track, start, end) != nil {
		t.Fatal("connected opposing headings")
	}
}
