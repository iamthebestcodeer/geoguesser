// Package geo has the coordinates, map projection and terrain the app uses.
package geo

import "math"

// LatLon is a position in degrees.
type LatLon struct{ Lat, Lon float64 }

// Box is an area between two parallels and two meridians.
type Box struct{ South, West, North, East float64 }

// Region is the area played in: New Jersey, New York City, the lower Hudson
// Valley and Long Island.
var Region = Box{South: 38.9, West: -75.7, North: 42.0, East: -72.0}

func (b Box) Center() LatLon { return LatLon{(b.South + b.North) / 2, (b.West + b.East) / 2} }

func (b Box) Contains(p LatLon) bool {
	return p.Lat >= b.South && p.Lat <= b.North && p.Lon >= b.West && p.Lon <= b.East
}

const (
	metresPerLat = 111045 // of WGS84, at 40.5 degrees north
	metresPerLon = 111480 // likewise, before the cosine
)

// Frame is a flat east/north plane in metres around an origin. It is good to a
// few metres over the tens of kilometres an aircraft can be heard across.
type Frame struct {
	Origin LatLon
	cos    float64
}

func NewFrame(o LatLon) Frame {
	return Frame{o, math.Cos(o.Lat * math.Pi / 180)}
}

func (f Frame) XY(p LatLon) (x, y float64) {
	return (p.Lon - f.Origin.Lon) * metresPerLon * f.cos, (p.Lat - f.Origin.Lat) * metresPerLat
}

func (f Frame) LatLon(x, y float64) LatLon {
	return LatLon{f.Origin.Lat + y/metresPerLat, f.Origin.Lon + x/(metresPerLon*f.cos)}
}

// Distance is the great-circle distance in metres.
func Distance(a, b LatLon) float64 {
	const r = math.Pi / 180
	s1, s2 := math.Sin((b.Lat-a.Lat)*r/2), math.Sin((b.Lon-a.Lon)*r/2)
	h := s1*s1 + math.Cos(a.Lat*r)*math.Cos(b.Lat*r)*s2*s2
	return 2 * 6371000 * math.Asin(math.Min(1, math.Sqrt(h)))
}

// Mercator projects to web map coordinates from 0 to 1.
func Mercator(p LatLon) (x, y float64) {
	s := math.Sin(p.Lat * math.Pi / 180)
	return p.Lon/360 + 0.5, 0.5 - math.Log((1+s)/(1-s))/(4*math.Pi)
}

// Unmercator is the inverse of Mercator.
func Unmercator(x, y float64) LatLon {
	return LatLon{math.Atan(math.Sinh(math.Pi*(1-2*y))) * 180 / math.Pi, (x - 0.5) * 360}
}
