package geo

import (
	"math"
	"testing"
)

func TestSeaLevel(t *testing.T) {
	for _, c := range []struct {
		name string
		at   LatLon
		want float64
	}{
		{"New York", LatLon{40.7, -74}, -33}, {"London", LatLon{51.5, 0}, 46},
		{"the dateline", LatLon{0, 180}, 21}, {"the pole", LatLon{-90, 10}, -30},
	} {
		if got := SeaLevel(c.at); math.Abs(got-c.want) > 4 {
			t.Errorf("%s: %.0f, want about %.0f", c.name, got, c.want)
		}
	}
}

func TestFrameDistances(t *testing.T) {
	for _, lat := range []float64{-60, 0, 30, 41, 65} {
		f := NewFrame(LatLon{lat, 20})
		q := f.LatLon(3000, 4000)
		if d := Distance(f.Origin, q); math.Abs(d-5000) > 25 { // of a sphere, so not quite
			t.Errorf("at %v: %.1f m", lat, d)
		}
		if x, y := f.XY(q); math.Abs(x-3000)+math.Abs(y-4000) > 1e-6 {
			t.Errorf("at %v: back to %v, %v", lat, x, y)
		}
	}
}
