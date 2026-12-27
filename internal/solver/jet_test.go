package solver

import (
	"context"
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

// TestJetWindSweep changes the bearing, speed, pitch, height, turn rate
// and wind direction. A second set includes stale velocity reports and
// an imperfect wind estimate. The search sees a still-air forecast until
// the optional final fit.
func TestJetWindSweep(t *testing.T) {
	if testing.Short() {
		t.Skip("24 simulated jet passes")
	}
	for _, noisy := range []bool{false, true} {
		var distances []float64
		hits, closeHits := 0, 0
		for i := range 12 {
			k := i
			if noisy {
				k += 12
			}
			speed := float64(85 + 10*(k%4))
			rate := float64(24+4*(k%3)) * math.Pi / 1800
			offset := float64(3000 + 750*(k%4))
			side := 1.
			if k%2 == 1 {
				side = -1
			}
			jet := leg(42, 0, 0, 0, speed, 50)
			jet.Meta.Type = "B738"
			fr := geo.NewFrame(center)
			si, co := math.Sincos(float64(k) * 2.4)
			for i := range jet.Points {
				p := &jet.Points[i]
				dt := p.T - 1.7e9 - 47
				bend := min(16., max(-16., dt))
				sn, cs := math.Sincos(bend * rate)
				x := side * (offset + speed*((1-cs)/rate+(dt-bend)*sn))
				y := speed * (sn/rate + (dt-bend)*cs)
				pos := fr.LatLon(x*co-y*si, x*si+y*co)
				p.Lat, p.Lon, p.VE, p.VN = pos.Lat, pos.Lon, float32(speed*(side*sn*co-cs*si)), float32(speed*(side*sn*si+cs*co))
				p.Alt = float32(450 + k*65)
			}
			wind := still(center, 0).Off(0, 4*math.Cos(float64(k)), 4*math.Sin(float64(k)))

			pitch, late := 310+float64(k)*15, 685.
			if noisy {
				pitch, late = 320+float64(k%10)*20, 865
				for j := range jet.Points {
					jet.Points[j].Alt = float32(400 + (k%7)*100)
				}
			}
			src := sound.Source{Path: sound.Paths(jet.Points)[0], Pitch: pitch, Gain: 1, Air: wind, Tone: true}
			clip := sound.Synthesize([]sound.Source{src}, func(path *sound.Path) sound.Vec {
				x, y := path.Frame.XY(center)
				return sound.Vec{X: x, Y: y, Z: 1.5}
			}, 1.7e9, 110, 2, uint64(k+7))
			clip.Start += side * late
			if noisy {
				for j := len(jet.Points) - 1; j > 0; j-- {
					a, b := &jet.Points[j], jet.Points[j-1]
					a.VE = .8*a.VE + .2*b.VE
					a.VN = .8*a.VN + .2*b.VN
				}
				wind = wind.Off(0, math.Cos(3*float64(k)), math.Sin(3*float64(k)))
			}
			rec := Recording{Clip: clip, TurnAir: func(context.Context, geo.LatLon, float64) *sound.Air { return wind }}
			a, err := rec.SolveRough(t.Context(), 1200, []flights.Track{jet}, nil, geo.FlatTerrain(), still, nil)
			if err != nil {
				t.Fatalf("pass %d: %v", k, err)
			}
			d := geo.Distance(a.Spot, center)
			distances = append(distances, d)
			if d < 50 {
				closeHits++
			}
			if d < 100 {
				hits++
			}
			if math.Abs(a.Clock) > 1200 || a.Matches[0].Hex != jet.Hex {
				t.Errorf("pass %d: %+v", k, a.Guess)
			}
		}
		slices.Sort(distances)
		median := (distances[5] + distances[6]) / 2
		t.Logf("noisy %t, under 50 m %d/12, under 100 m %d/12, median %.1f m, max %.1f m", noisy, closeHits, hits, median, distances[11])
		if (!noisy && hits < 11) || median > 200 || distances[11] > 500 {
			t.Errorf("noisy %t, unexpected distances %v", noisy, distances)
		}
	}
}

// A constant-speed arc crosses the ±π angle boundary. A common
// direction error should shrink without altering climb or ground speed.
func TestFitHeadings(t *testing.T) {
	frame := geo.NewFrame(center)
	const rate = .04
	const speed = 100.
	const bias = .06
	var points []flights.Point
	for i := -6; i <= 6; i++ {
		dt := float64(i) * 2
		a := math.Pi + rate*dt
		q := frame.LatLon(speed*math.Sin(a)/rate, -speed*math.Cos(a)/rate)
		points = append(points, flights.Point{T: dt, Lat: q.Lat, Lon: q.Lon, VE: float32(speed * math.Cos(a+bias)), VN: float32(speed * math.Sin(a+bias)), VU: -3})
	}
	// A separate report after a gap must have no effect on the fit.
	last := flights.Point{T: 100, VE: 70, VN: 70}
	points = append(points, last)
	fitHeadings(points)
	if points[len(points)-1] != last {
		t.Fatal("changed isolated fix")
	}
	for _, p := range points[:len(points)-1] {
		x, y := float64(p.VE), float64(p.VN)
		a := math.Pi + rate*p.T
		if math.Abs(math.Hypot(x, y)-speed) > .001 || p.VU != -3 || math.Hypot(x-speed*math.Cos(a), y-speed*math.Sin(a)) > speed*bias/2 {
			t.Fatalf("bad heading correction at %.1f: %v", p.T, p)
		}
	}
}
