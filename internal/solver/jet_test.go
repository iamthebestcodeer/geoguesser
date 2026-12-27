package solver

import (
	"math"
	"slices"
	"testing"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

func TestJetWithUncertainClock(t *testing.T) {
	for _, side := range []float64{1, -1} {
		jet := leg(7, 0, 0, 0, 105, 50)
		jet.Meta.Type = "A320"
		frame := geo.NewFrame(center)
		const speed = 105.
		const rate = math.Pi / 60
		for i := range jet.Points {
			p := &jet.Points[i]
			dt := p.T - 1.7e9 - 50
			bend := min(15., max(-15., dt))
			sn, cs := math.Sincos(bend * rate)
			x := side * (3600 + speed*((1-cs)/rate+(dt-bend)*sn))
			y := speed * (sn/rate + (dt-bend)*cs)
			pos := frame.LatLon(x, y)
			p.Lat, p.Lon, p.VE, p.VN = pos.Lat, pos.Lon, float32(side*speed*sn), float32(speed*cs)
		}
		clip := sound.Synthesize([]sound.Source{{Path: sound.Paths(jet.Points)[0], Pitch: 455, Gain: 1, Air: still(center, 0), Tone: true}}, func(p *sound.Path) sound.Vec {
			x, y := p.Frame.XY(center)
			return sound.Vec{X: x, Y: y, Z: 1.5}
		}, 1.7e9, 120, 2, 13)
		clip.Start += side * 795
		decoy := leg(8, 10000, 5000, 40, 102, 50)
		decoy.Meta.Type = "B738"
		for i := range decoy.Points {
			decoy.Points[i].T += side * 795
		}
		rough := jet
		rough.Points = nil
		for i, p := range jet.Points {
			if i%3 == 0 {
				rough.Points = append(rough.Points, p)
			}
		}
		fetch := func(ids []uint32) ([]flights.Track, []flights.Track, error) {
			if slices.Contains(ids, jet.Hex) {
				return []flights.Track{jet, decoy}, []flights.Track{jet}, nil
			}
			return nil, nil, nil
		}
		rec := Recording{Clip: clip}
		rec.measure()
		// A straight track alone cannot resolve an unknown time even
		// when the recording has a clear whine.
		if _, _, err := rec.turningJet(t.Context(), 1800, []flights.Track{decoy}, nil, geo.FlatTerrain(), still, Answer{}); err != ErrNothing {
			t.Fatalf("straight decoy: %v", err)
		}
		if _, _, err := rec.turningJet(t.Context(), 1800, []flights.Track{rough}, func([]uint32) ([]flights.Track, []flights.Track, error) { return nil, nil, nil }, geo.FlatTerrain(), still, Answer{}); err != ErrNothing {
			t.Fatalf("missing confirmation: %v", err)
		}
		a, err := rec.SolveRough(t.Context(), 1800, []flights.Track{rough, decoy}, fetch, geo.FlatTerrain(), still, nil)
		if err != nil {
			t.Errorf("side %g: %v", side, err)
			continue
		}
		if d := geo.Distance(a.Spot, center); d > 150 || math.Abs(a.Clock+side*795) > 2 || a.Matches[0].Hex != jet.Hex {
			t.Errorf("side %g: %.0fm off, clock %.2f, matches %v", side, d, a.Clock, a.Matches)
		}
	}
}

func TestTurnCoursePreservesSpeedAndOriginalTrack(t *testing.T) {
	jet := leg(10, 0, 0, 0, 100, 50)
	i := len(jet.Points) / 2
	p := &jet.Points[i]
	// The velocity report points away from both neighbouring positions.
	p.VE, p.VN = 28, 96
	f := flight{track: jet, path: sound.Paths(jet.Points)[0]}
	course := turnCourse(&f, p.T-30, 60)
	_, v := course.At(p.T)
	if math.Abs(v.X) > .01 || math.Abs(v.Y-100) > .01 {
		t.Fatalf("corrected velocity %+v", v)
	}
	if p.VE != 28 || p.VN != 96 {
		t.Fatal("modified shared traffic")
	}
}
