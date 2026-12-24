package solver

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// A rough position several grid cells off should not constrain the peaks
// considered after the precise path becomes available.
func TestRegionalShortlistBeforeLocalization(t *testing.T) {
	ctx := context.Background()
	exact := []flights.Track{leg(1, 1100, 0, 0, 60, 55)}
	rough := []flights.Track{leg(1, 1850, 0, 0, 60, 55), leg(2, 1000000, 0, 0, 60, 55)}
	rec := Recording{Clip: heardAt(exact, center)}
	terrain := geo.FlatTerrain()
	want, err := rec.SolveRough(ctx, 5, exact, nil, terrain, still, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	fetch := func(ids []uint32) ([]flights.Track, []flights.Track, error) {
		calls++
		if !slices.Equal(ids, []uint32{1}) {
			t.Fatalf("unexpected aircraft %x", ids)
		}
		return exact, exact, nil
	}
	got, err := rec.SolveRough(ctx, 5, rough, fetch, terrain, still, nil)
	if err != nil || calls != 1 || !reflect.DeepEqual(got.Guess, want.Guess) || !reflect.DeepEqual(got.Others, want.Others) || got.Tried <= want.Tried {
		t.Fatalf("shortlist calls %d, error %v, got %+v, want %+v", calls, err, got.Guess, want.Guess)
	}
}

func TestRegionalShortlistUnavailable(t *testing.T) {
	tracks := []flights.Track{leg(1, 1000, 0, 0, 60, 55)}
	rec := Recording{Clip: heardAt(tracks, center)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	unavailable := func([]uint32) ([]flights.Track, []flights.Track, error) {
		calls++
		return nil, nil, nil
	}
	got, err := rec.SolveRough(ctx, 5, tracks, unavailable, geo.FlatTerrain(), still, nil)
	if err != nil || calls != 1 || len(got.Matches) == 0 || got.Matches[0].Hex != 1 {
		t.Fatalf("rough fallback failed after %d calls: %v, %+v", calls, err, got.Guess)
	}
	cancel()
	if _, err := rec.SolveRough(ctx, 5, tracks, unavailable, geo.FlatTerrain(), still, nil); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancelled screen made %d total calls, error %v", calls, err)
	}
}

func TestScreenRejectsReplacedTrack(t *testing.T) {
	track := leg(1, 1000, 0, 0, 60, 55)
	rec := Recording{Clip: heardAt([]flights.Track{track}, center)}
	_, n, cached := rec.roughCandidates(context.Background(), []flights.Track{track}, geo.FlatTerrain(), still)
	f := flight{track: track, path: sound.Paths(track.Points)[0]}
	if n == 0 || len(cached.scores(&f)) != n {
		t.Fatal("unchanged path missed")
	}
	f.tone = true
	if cached.scores(&f) != nil {
		t.Fatal("reused different pitch band")
	}
	f.tone = false
	track.Points[1].Alt++
	if cached.scores(&f) != nil {
		t.Fatal("reused replaced track")
	}
}
