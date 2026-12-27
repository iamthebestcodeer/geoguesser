// Package sound models what an aircraft sounds like from the ground, and
// measures recordings of it.
package sound

import (
	"math"
	"sync"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
)

const (
	pathStep = 0.5               // seconds between a path's samples
	maxGap   = flights.ReportGap // seconds without a report before a flight counts as lost
)

// Vec is a position in metres or a velocity in metres per second: east, north, up.
type Vec struct{ X, Y, Z float64 }

func (a Vec) sub(b Vec) Vec        { return Vec{a.X - b.X, a.Y - b.Y, a.Z - b.Z} }
func (a Vec) dot(b Vec) float64    { return a.X*b.X + a.Y*b.Y + a.Z*b.Z }
func (a Vec) norm() float64        { return math.Sqrt(a.dot(a)) }
func lerp(a, b, f float64) float64 { return a + (b-a)*f }
func mix(a, b Vec, f float64) Vec {
	return Vec{lerp(a.X, b.X, f), lerp(a.Y, b.Y, f), lerp(a.Z, b.Z, f)}
}

// Path is an unbroken stretch of a flight, resampled evenly.
type Path struct {
	Frame  geo.Frame
	Start  float64 // unix seconds
	step   float64 // seconds between samples
	pos    []Vec
	vel    []Vec
	lo, hi Vec // the corners of the box it stays in
}

// Near tells whether any of the path may lie within so many metres of a place.
func (p *Path) Near(at geo.LatLon, metres float64) bool {
	x, y := p.Frame.XY(at)
	return x > p.lo.X-metres && x < p.hi.X+metres && y > p.lo.Y-metres && y < p.hi.Y+metres
}

// End is the time of the last sample.
func (p *Path) End() float64 { return p.Start + float64(len(p.pos)-1)*p.step }

// At is where the aircraft was and how it moved, held at the ends.
func (p *Path) At(t float64) (pos, vel Vec) {
	i := (t - p.Start) / p.step
	if i <= 0 {
		return p.pos[0], p.vel[0]
	}
	n := int(i)
	if n >= len(p.pos)-1 {
		return p.pos[len(p.pos)-1], p.vel[len(p.vel)-1]
	}
	f := i - float64(n)
	return mix(p.pos[n], p.pos[n+1], f), mix(p.vel[n], p.vel[n+1], f)
}

// Paths splits a track at its gaps and smooths each stretch: cubic between the
// reported positions, using the reported velocities.
func Paths(points []flights.Point) []*Path { return PathsEvery(points, pathStep) }

// PathsEvery is Paths with samples farther apart, which take less memory.
func PathsEvery(points []flights.Point, step float64) []*Path {
	var out []*Path
	stretches(points, func(pts []flights.Point) { out = append(out, newPath(pts, step)) })
	return out
}

// SearchPaths supplies a coarse trajectory and a concurrency-safe way
// to refine only that stretch. Nearby guesses share the refinement.
func SearchPaths(points []flights.Point, add func(*Path, func() *Path)) {
	stretches(points, func(pts []flights.Point) {
		add(newPath(pts, 4), sync.OnceValue(func() *Path { return newPath(pts, pathStep) }))
	})
}

func stretches(points []flights.Point, add func([]flights.Point)) {
	points = spaced(points)
	for i := 0; i < len(points); {
		j := i + 1
		for j < len(points) && points[j].T-points[j-1].T <= maxGap {
			j++
		}
		if j-i >= 3 {
			add(points[i:j])
		}
		i = j
	}
}

// spaced leaves out reports that repeat a moment, which would have the
// aircraft jump in no time.
func spaced(in []flights.Point) []flights.Point {
	const least = 0.4
	// Keep an already ordered track by reference for lazy refinement.
	ordered := true
	for i := 1; i < len(in); i++ {
		if !(in[i].T-in[i-1].T >= least) {
			ordered = false
			break
		}
	}
	if ordered {
		return in
	}
	out := make([]flights.Point, 0, len(in))
	for _, p := range in {
		if len(out) == 0 || p.T-out[len(out)-1].T >= least {
			out = append(out, p)
		}
	}
	return out
}

func point(frame geo.Frame, q flights.Point) (Vec, Vec) {
	x, y := frame.XY(geo.LatLon{Lat: q.Lat, Lon: q.Lon})
	return Vec{x, y, float64(q.Alt)}, Vec{float64(q.VE), float64(q.VN), float64(q.VU)}
}

func interpolate(a, va, b, vb Vec, h, f float64) (Vec, Vec) {
	f2, f3 := f*f, f*f*f
	h00, h10, h01, h11 := 2*f3-3*f2+1, f3-2*f2+f, 3*f2-2*f3, f3-f2
	cub := func(a, va, b, vb float64) float64 { return h00*a + h10*h*va + h01*b + h11*h*vb }
	return Vec{cub(a.X, va.X, b.X, vb.X), cub(a.Y, va.Y, b.Y, vb.Y), lerp(a.Z, b.Z, f)}, mix(va, vb, f)
}

func newPath(pts []flights.Point, step float64) *Path {
	mid := pts[len(pts)/2]
	p := &Path{Frame: geo.NewFrame(geo.LatLon{Lat: mid.Lat, Lon: mid.Lon}), Start: pts[0].T, step: step}
	// Allocate once even for a long, uninterrupted flight. The loop
	// below still determines the endpoint for fractional steps.
	if n := int((pts[len(pts)-1].T-p.Start)/step) + 1; n > 0 && n <= 1<<20 {
		p.pos, p.vel = make([]Vec, 0, n), make([]Vec, 0, n)
	}
	k := 0
	a, va := point(p.Frame, pts[0])
	b, vb := point(p.Frame, pts[1])
	for t := p.Start; t <= pts[len(pts)-1].T; t += step {
		for k < len(pts)-2 && t > pts[k+1].T {
			k++
			a, va = b, vb
			b, vb = point(p.Frame, pts[k+1])
		}
		h := pts[k+1].T - pts[k].T
		f := (t - pts[k].T) / h
		pos, vel := interpolate(a, va, b, vb, h, f)
		p.pos = append(p.pos, pos)
		p.vel = append(p.vel, vel)
	}
	p.lo, p.hi = p.pos[0], p.pos[0]
	for _, q := range p.pos {
		p.lo.X, p.lo.Y = min(p.lo.X, q.X), min(p.lo.Y, q.Y)
		p.hi.X, p.hi.Y = max(p.hi.X, q.X), max(p.hi.Y, q.Y)
	}
	return p
}

// Heard is what reaches a listener at one moment.
type Heard struct {
	Shift    float64 // heard frequency over emitted
	Distance float64 // from where the sound left the aircraft, metres
	OK       bool    // whether the flight is known at the time it left
}

// Hear models the listener's view of the path at times t0, t0+step and so on.
// The sound heard at any moment left the aircraft earlier, from elsewhere, and
// was carried along by the wind.
func (p *Path) Hear(at Vec, t0, step float64, air *Air, out []Heard) {
	end := p.End()
	pos, _ := p.At(t0)
	delay, trend := pos.sub(at).norm()/340, 0.0
	// The listener stays put and level flight often repeats the same
	// altitude for many frames. Reuse only exact height matches.
	lo := air.listener(at.Z)
	height := math.NaN()
	var speed, k float64
	var wind Vec
	for i := range out {
		t := t0 + float64(i)*step
		var v, to Vec
		var r float64
		// Each pass shrinks the error by the aircraft's Mach number, and going
		// on as over the last moments is already close.
		last, passes := delay, 2
		delay += trend
		if i < 2 {
			passes = 6
		}
		for range passes {
			var q Vec
			q, v = p.At(t - delay)
			if q.Z != height {
				height = q.Z
				speed, wind = air.above(lo, height)
				k = speed*speed - wind.dot(wind)
			}
			// Seen from the moving air, the sound goes straight to where the
			// listener will have drifted to: |to - wind*delay| = c*delay.
			to = at.sub(q)
			r = to.norm()
			w := wind.dot(to)
			delay = (math.Sqrt(w*w+k*r*r) - w) / k
		}
		if i > 0 {
			trend = delay - last
		}
		e := t - delay
		n := to.sub(Vec{wind.X * delay, wind.Y * delay, 0})
		distance := max(n.norm(), 1)
		c := speed + n.dot(wind)/distance
		out[i] = Heard{c / (c - n.dot(v)/distance), max(r, 1), e >= p.Start && e <= end}
	}
}

// StraightPath joins two reports with a constant velocity estimated
// from their displacement. Only for testing a possible missing pass.
func StraightPath(a, b flights.Point, e, n, u float64) *Path {
	a.VE, a.VN, a.VU = float32(e), float32(n), float32(u)
	b.VE, b.VN, b.VU = a.VE, a.VN, a.VU
	return newPath([]flights.Point{a, b}, pathStep)
}
