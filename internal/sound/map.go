package sound

import (
	"math"
	"sort"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
)

// MapPath holds the original reports. Expanding every flight worldwide
// to half-second samples would keep hours of unrelated tracks in RAM.
type MapPath struct {
	Frame  geo.Frame
	Start  float64
	points []flights.Point
	end    float64
	lo, hi Vec
}

func MapPaths(points []flights.Point) []MapPath {
	var out []MapPath
	stretches(points, func(pts []flights.Point) {
		mid := pts[len(pts)/2]
		p := MapPath{Frame: geo.NewFrame(geo.LatLon{Lat: mid.Lat, Lon: mid.Lon}), Start: pts[0].T, points: pts}
		p.end = p.Start + math.Floor((pts[len(pts)-1].T-p.Start)/pathStep)*pathStep
		// The cubic lies inside the convex hull of its Bezier control
		// points. Include the horizontal tangents even on a sharp turn.
		include := func(x, y float64) {
			p.lo.X, p.lo.Y = min(p.lo.X, x), min(p.lo.Y, y)
			p.hi.X, p.hi.Y = max(p.hi.X, x), max(p.hi.Y, y)
		}
		for i, q := range pts {
			a, v := point(p.Frame, q)
			include(a.X, a.Y)
			if i > 0 {
				h := (q.T - pts[i-1].T) / 3
				include(a.X-h*v.X, a.Y-h*v.Y)
			}
			if i+1 < len(pts) {
				h := (pts[i+1].T - q.T) / 3
				include(a.X+h*v.X, a.Y+h*v.Y)
			}
		}
		out = append(out, p)
	})
	return out
}

func (p *MapPath) End() float64 { return p.end }
func (p *MapPath) Near(at geo.LatLon, radius float64) bool {
	x, y := p.Frame.XY(at)
	return x >= p.lo.X-radius && x <= p.hi.X+radius && y >= p.lo.Y-radius && y <= p.hi.Y+radius
}

// Detailed builds a path only for a selected aircraft or a nearby pass.
func (p *MapPath) Detailed() *Path { return newPath(p.points, pathStep) }

// At samples the same two half-second knots as Path.At.
func (p *MapPath) At(t float64) (Vec, Vec) {
	t = min(p.end, max(p.Start, t))
	i := (t - p.Start) / pathStep
	n := math.Floor(i)
	left := p.Start + n*pathStep
	pts := p.points
	j := 1 + sort.Search(len(pts)-1, func(k int) bool { return pts[k+1].T >= left })
	knot := func(tm float64) (Vec, Vec) {
		for j < len(pts)-1 && pts[j].T < tm {
			j++
		}
		a, va := point(p.Frame, pts[j-1])
		b, vb := point(p.Frame, pts[j])
		h := pts[j].T - pts[j-1].T
		return interpolate(a, va, b, vb, h, (tm-pts[j-1].T)/h)
	}
	a, va := knot(left)
	if i == n {
		return a, va
	}
	b, vb := knot(left + pathStep)
	return mix(a, b, i-n), mix(va, vb, i-n)
}
