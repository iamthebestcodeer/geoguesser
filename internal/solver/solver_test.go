package solver

import (
	"context"
	"errors"
	"math"
	"testing"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

var center = geo.LatLon{Lat: 40.5, Lon: -74.3}

// leg is a straight flight through a point given in metres from the center.
func leg(hex uint32, x, y, course, speed, passes float64) flights.Track {
	f := geo.NewFrame(center)
	sin, cos := math.Sincos(course * math.Pi / 180)
	t := flights.Track{Hex: hex, Meta: flights.Meta{Type: "C172"}}
	for at := -60.0; at <= 180; at += 4 {
		d := (at - passes) * speed
		p := f.LatLon(x+sin*d, y+cos*d)
		t.Points = append(t.Points, flights.Point{T: 1.7e9 + at, Lat: p.Lat, Lon: p.Lon, Alt: 600, VE: float32(speed * sin), VN: float32(speed * cos)})
	}
	return t
}

func still(geo.LatLon, float64) *sound.Air {
	return sound.NewAir([]sound.Layer{{Temperature: 5}})
}

func heardAt(tracks []flights.Track, at geo.LatLon) sound.Clip {
	var src []sound.Source
	for i, t := range tracks {
		src = append(src, sound.Source{Path: sound.Paths(t.Points)[0], Pitch: 80 + 17*float64(i), Gain: 1, Air: still(at, 0)})
	}
	return sound.Synthesize(src, func(p *sound.Path) sound.Vec {
		x, y := p.Frame.XY(at)
		return sound.Vec{X: x, Y: y, Z: 1.5}
	}, 1.7e9, 120, 3, 3)
}

func TestSolve(t *testing.T) {
	near := []flights.Track{leg(1, 1000, 0, 0, 55, 40), leg(2, 0, -1500, 70, 65, 85)}
	decoys := []flights.Track{leg(3, 20000, 9000, 200, 60, 40), leg(4, -30000, 12000, 95, 50, 85)}
	a, err := Solve(context.Background(), heardAt(near, center), append(decoys, near...), geo.FlatTerrain(), still, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := geo.Distance(a.Spot, center); d > 100 {
		t.Errorf("%.0f m off: %+v", d, a)
	}
	if len(a.Matches) != 2 {
		t.Errorf("recognized %+v, want flights 1 and 2", a.Matches)
	}
}

// One straight flight sounds the same from both sides: one of the answers must
// be the spot.
func TestSolveMirrored(t *testing.T) {
	one := []flights.Track{leg(1, 1200, 0, 0, 60, 60)}
	a, err := Solve(context.Background(), heardAt(one, center), one, geo.FlatTerrain(), still, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range append([]Guess{a.Guess}, a.Others...) {
		if geo.Distance(g.Spot, center) < 200 {
			return
		}
	}
	t.Errorf("neither side found: %+v", a)
}

func TestSolveSilence(t *testing.T) {
	quiet := heardAt(nil, center)
	if a, err := Solve(context.Background(), quiet, []flights.Track{leg(1, 1000, 0, 0, 55, 40)}, geo.FlatTerrain(), still, nil); !errors.Is(err, ErrNothing) {
		t.Errorf("found %+v, %v in noise", a, err)
	}
}

// A turning jet has no other side to be mirrored to: its lone tone alone gives
// the spot, as in colsto's video.
func TestSolveTurningJet(t *testing.T) {
	jet := leg(1, 0, 0, 0, 90, 60)
	jet.Meta.Type = "CRJ9"
	f := geo.NewFrame(center)
	x, y := 2500.0, -5000.0
	for i := range jet.Points {
		at := float64(i)*4 - 60
		course := min(max((at-50)*3, 0), 100) * math.Pi / 180 // right, from 50 s on
		v, u := 90*math.Sin(course), 90*math.Cos(course)
		x, y = x+4*v, y+4*u
		p := f.LatLon(x, y)
		jet.Points[i].Lat, jet.Points[i].Lon, jet.Points[i].VE, jet.Points[i].VN = p.Lat, p.Lon, float32(v), float32(u)
	}
	clip := sound.Synthesize([]sound.Source{{Path: sound.Paths(jet.Points)[0], Pitch: 390, Gain: 0.4, Air: still(center, 0), Tone: true}},
		func(p *sound.Path) sound.Vec {
			x, y := p.Frame.XY(center)
			return sound.Vec{X: x, Y: y, Z: 1.5}
		}, 1.7e9, 120, 3, 3)
	a, err := Solve(context.Background(), clip, []flights.Track{jet, leg(2, 20000, 9000, 200, 60, 40)}, geo.FlatTerrain(), still, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := geo.Distance(a.Spot, center); d > 150 {
		t.Errorf("%.0f m off: %+v", d, a)
	}
}
