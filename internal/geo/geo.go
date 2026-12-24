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

// World is everywhere.
var World = Box{South: -90, West: -180, North: 90, East: 180}

// Frame is a flat east/north plane in metres around an origin. It is good to a
// few metres over the tens of kilometres an aircraft can be heard across.
type Frame struct {
	Origin   LatLon
	lat, lon float64 // metres to a degree of WGS84 there
}

func NewFrame(o LatLon) Frame {
	r := o.Lat * math.Pi / 180
	return Frame{o, 111132.95 - 559.82*math.Cos(2*r) + 1.17*math.Cos(4*r),
		max(1, 111412.84*math.Cos(r)-93.5*math.Cos(3*r)+0.12*math.Cos(5*r))}
}

func (f Frame) XY(p LatLon) (x, y float64) {
	return (p.Lon - f.Origin.Lon) * f.lon, (p.Lat - f.Origin.Lat) * f.lat
}

func (f Frame) LatLon(x, y float64) LatLon {
	return LatLon{f.Origin.Lat + y/f.lat, f.Origin.Lon + x/f.lon}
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
