package geo

import (
	_ "embed"
	"math"
)

// geoid.bin is EGM96, by the US National Geospatial-Intelligence Agency: how far
// sea level lies above the GPS ellipsoid, in whole metres every 2 degrees, from
// 90 N 180 W on, row by row.
//
//go:embed geoid.bin
var geoid string

const (
	geoidRows = 91
	geoidCols = 180
)

// SeaLevel is how many metres sea level lies above the ellipsoid that GPS
// altitudes are from.
func SeaLevel(p LatLon) float64 {
	y := min(max((90-p.Lat)/2, 0), geoidRows-1.001)
	x := math.Mod(p.Lon/2+90+geoidCols, geoidCols)
	x0, y0 := int(x), int(y)
	fx, fy := x-float64(x0), y-float64(y0)
	at := func(x, y int) float64 { return float64(int8(geoid[y*geoidCols+x%geoidCols])) }
	return (at(x0, y0)*(1-fx)+at(x0+1, y0)*fx)*(1-fy) + (at(x0, y0+1)*(1-fx)+at(x0+1, y0+1)*fx)*fy
}
