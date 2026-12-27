package sound

import (
	"math"
	"slices"
	"testing"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
)

// flyby is a level flight east over the origin at 60 m/s, 500 m up.
func flyby() *Path {
	f := geo.NewFrame(geo.LatLon{Lat: 40.5, Lon: -74})
	var pts []flights.Point
	for i := -60; i <= 60; i++ {
		at := f.LatLon(float64(i)*180, 0)
		pts = append(pts, flights.Point{T: float64(1000 + i*3), Lat: at.Lat, Lon: at.Lon, Alt: 500, VE: 60})
	}
	return Paths(pts)[0]
}

// even is air of 20 degrees at every height, 343.2 m/s, in a wind.
func even(e, n float64) *Air {
	return NewAir([]Layer{{0, 20, e, n, 0}, {12000, 20, e, n, 0}})
}

func TestHearMatchesTheory(t *testing.T) {
	const v, h = 60.0, 500.0
	c := 331.3 * math.Sqrt(1+20/273.15)
	p := flyby()
	got := make([]Heard, 100)
	p.Hear(Vec{}, 950, 1, even(0, 0), got)
	for i, got := range got {
		// The emission time solves t = e + sqrt(h² + (v(e-1000))²)/c.
		at := 950 + float64(i) - 1000
		k := 1 - v*v/c/c
		e := (at - math.Sqrt(at*at-k*(at*at-h*h/c/c))) / k
		r := math.Hypot(h, v*e)
		want := 1 / (1 + v*v*e/r/c)
		if math.Abs(got.Shift-want) > 1e-4 || math.Abs(got.Distance-r) > 2 {
			t.Fatalf("at %v: %+v, want shift %v from %v m", at, got, want, r)
		}
	}
}

// Against published values for sea level.
func TestSpeedOfSound(t *testing.T) {
	for _, c := range []struct{ celsius, humidity, want float64 }{
		{0, 0, 331.3}, {20, 0, 343.2}, {20, 0.5, 343.8}, {20, 1, 344.5}, {-10, 1, 325.3},
	} {
		if got := speedOfSound(c.celsius, c.humidity, 0); math.Abs(got-c.want) > 0.15 {
			t.Errorf("%v °C, humidity %v: %.2f, want %v", c.celsius, c.humidity, got, c.want)
		}
	}
}

// The shift is how fast the emission time runs against the listener's clock,
// whatever the wind and the layers do to the way.
func TestHearShiftIsRateOfDelay(t *testing.T) {
	p := flyby()
	air := NewAir([]Layer{{0, 25, 3, -4, 0.9}, {300, 21, 9, 5, 0.7}, {1000, 15, 14, 8, 0.4}})
	const dt = 0.01
	at := Vec{X: 200, Y: 800}
	h := make([]Heard, 6000)
	p.Hear(at, 970, dt, air, h)
	c, wind := air.between(0, 500)
	emitted := func(i int) float64 {
		t := 970 + float64(i)*dt
		lo, hi := t-30, t
		for range 60 {
			e := (lo + hi) / 2
			q, _ := p.At(e)
			d := t - e
			to := at.sub(q).sub(Vec{wind.X * d, wind.Y * d, 0})
			if to.norm() > c*d {
				hi = e
			} else {
				lo = e
			}
		}
		return lo
	}
	for i := 100; i < len(h)-100; i += 400 {
		want := (emitted(i+50) - emitted(i-50)) / (100 * dt)
		if math.Abs(h[i].Shift-want) > 2e-4 {
			t.Errorf("at %v: shift %v, want %v", i, h[i].Shift, want)
		}
	}
}

func TestPathsSplitAtGaps(t *testing.T) {
	var pts []flights.Point
	for i := range 20 {
		at := float64(i * 3)
		if i >= 10 {
			at += 100
		}
		pts = append(pts, flights.Point{T: at, Lat: 40.5, Lon: -74})
	}
	if n := len(Paths(pts)); n != 2 {
		t.Errorf("%d paths, want 2", n)
	}
}

func TestPathsWithRepeatedReports(t *testing.T) {
	var pts []flights.Point
	for i := range 20 {
		p := flights.Point{T: float64(i * 3), Lat: 40.5 + float64(i)*0.001, Lon: -74, VN: 37}
		pts = append(pts, p, p)
	}
	h := make([]Heard, 60)
	Paths(pts)[0].Hear(Vec{X: 500}, 0, 1, even(0, 0), h)
	for _, v := range h {
		if math.IsNaN(v.Shift) || math.IsNaN(v.Distance) {
			t.Fatalf("%+v", v)
		}
	}
}

func TestMatchFindsPitch(t *testing.T) {
	p := flyby()
	clip := Synthesize([]Source{{p, 97, 1, even(0, 0), false}}, func(*Path) Vec { return Vec{Y: 900} }, 940, 120, 4, 7)
	r := Analyze(clip).Ridge(Hum, 0)
	score := func(y float64) (float32, float64) {
		h := make([]Heard, len(r.Frames))
		p.Hear(Vec{Y: y}, r.Start, FrameHop, even(0, 0), h)
		w := make([]float32, len(h))
		for i := range w {
			w[i] = 1
		}
		s, k := r.Match(h, w, make([]float32, Pitches))
		if s2, _ := r.Clone().Match(h, w, make([]float32, Pitches)); s2 != s {
			t.Error("a clone scores differently")
		}
		return s, Hum.Hz(k)
	}
	right, pitch := score(900)
	if right < 15 || math.Abs(pitch-97) > 1 {
		t.Errorf("score %v at %v Hz, want a clear match at 97", right, pitch)
	}
	if wrong, _ := score(3500); wrong > right*0.8 {
		t.Errorf("a spot 2.6 km off scores %v against %v", wrong, right)
	}
}

// A later moment, reached step by step, has to agree with starting there.
func TestHearStepsKeepUp(t *testing.T) {
	var pts []flights.Point
	for i := range 60 {
		a := float64(i) / 12 // a fast, tight turn
		pts = append(pts, flights.Point{T: 1000 + float64(i)*3, Lat: 40.5 + 0.02*math.Sin(a), Lon: -74 + 0.02*math.Cos(a), Alt: 600,
			VE: float32(-0.02 * math.Sin(a) * 84600 / 36), VN: float32(0.02 * math.Cos(a) * 111200 / 36)})
	}
	p := Paths(pts)[0]
	at := Vec{X: 900, Y: -400}
	air := even(6, -3)
	steps := make([]Heard, 280)
	p.Hear(at, 1010, 0.5, air, steps)
	for i, h := range steps {
		var one [1]Heard
		p.Hear(at, 1010+float64(i)*0.5, 0.5, air, one[:])
		if math.Abs(h.Shift-one[0].Shift) > 2e-4 || math.Abs(h.Distance-one[0].Distance) > 2 {
			t.Fatalf("at %d: %+v, want %+v", i, h, one[0])
		}
	}
}

func TestSustained(t *testing.T) {
	const n, pitch = 31, 250
	r := &Ridges{band: Hum, every: 1}
	heard, weights := make([]Heard, n), make([]float32, n)
	for i := range n {
		heard[i] = Heard{Shift: 1, OK: true}
		weights[i] = 1
		row := make([]float32, Hum.bins)
		// A slowly rising engine note and a brighter, unrelated line
		// jumping between two pitches every frame.
		off := int(Hum.margin/LogStep + 0.5)
		row[off+pitch+i-n/2] = 5
		row[off+pitch+100+10*(i%2)] = 6
		r.Frames = append(r.Frames, row)
	}
	score := r.Sustained(heard, weights, pitch)
	want := (5*n - (n - 1)) / math.Sqrt(n)
	if math.Abs(score-want) > 1e-5 || score <= r.Sustained(heard, weights, pitch+100) {
		t.Fatalf("slow drift scored %.2f, want %.2f and ahead of jumping line", score, want)
	}
	weights[n/2] = 0
	if r.Sustained(heard, weights, pitch) != 0 {
		t.Fatal("compared a track missing part of the pass")
	}
}

func TestAddRows(t *testing.T) {
	row := make([]float32, Pitches+4)
	for i := range row {
		row[i] = float32(math.Cos(float64(i)))
	}
	for _, n := range []int{1, 7, 8, 9, Hum.pitches, Tone.pitches, Hum.pitches / 2, Tone.pitches / 2} {
		want, got := append([]float32(nil), row...), append([]float32(nil), row...)
		w := [4]float32{0.12, 0.34, 0.56, 0.78}
		addScalar(want[:n], row[1:], row[2:], row[3:], row[4:], w)
		addRows(got[:n], row[1:], row[2:], row[3:], row[4:], w)
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("length %d bin %d: got %g want %g", n, i, got[i], want[i])
			}
		}
	}
}

func TestSlidingLevels(t *testing.T) {
	for _, n := range []int{1, 37, 60, 61, 101, 500} {
		for _, period := range []int{1, 3, 31, 107} {
			row := make([]float32, n)
			for i := range row {
				row[i] = float32((i*13 + n) % period)
			}
			for _, stride := range []int{4, 8} {
				var win levelWindow
				for i := 0; i < n; i += stride {
					lo, hi := max(0, i-50), min(n, i+51)
					sorted := slices.Clone(row[lo:hi])
					slices.Sort(sorted)
					if !slices.Equal(win.move(row, lo, hi), sorted) {
						t.Fatalf("size %d period %d window [%d,%d)", n, period, lo, hi)
					}
				}
			}
		}
	}
}

func TestWorkerLimit(t *testing.T) {
	for _, tc := range []struct {
		cpus  int
		limit string
		want  int
	}{{1, "", 1}, {8, "", 7}, {8, "4", 4}, {8, "0", 7}, {8, "bad", 7}, {64, "128", 8}} {
		if n := workerCount(tc.cpus, tc.limit); n != tc.want {
			t.Fatalf("%+v: got %d workers", tc, n)
		}
	}
}

func TestLevelIndex(t *testing.T) {
	for n := 0; n <= 128; n++ {
		v := make([]float32, n)
		for i := range v {
			v[i] = float32(i/3 - 20)
		}
		check := func(x float32) {
			want, _ := slices.BinarySearch(v, x)
			if got := levelIndex(v, x); got != want {
				t.Fatalf("n=%d x=%g: index %d, want %d", n, x, got, want)
			}
		}
		for x := float32(-21); x <= 24; x += 0.5 {
			check(x)
		}
		check(float32(math.NaN()))
		if n > 0 {
			v[0] = float32(math.NaN())
			check(-21)
			check(float32(math.NaN()))
		}
	}
}

func TestSearchPaths(t *testing.T) {
	var pts []flights.Point
	for _, t0 := range []float64{100, 500} {
		for _, d := range []float64{0, 0.2, 2, 7, 12, 16.5} {
			pts = append(pts, flights.Point{T: t0 + d, Alt: float32(550 + d), VN: 55, Lat: 40 + d/2000, Lon: -74})
		}
	}
	want := Paths(pts)
	n := 0
	SearchPaths(pts, func(coarse *Path, full func() *Path) {
		var got [8]*Path
		Parallel(len(got), func(_, i int) { got[i] = full() })
		for _, p := range got {
			if p != got[0] || p.Start != coarse.Start || p.End() != want[n].End() || !slices.Equal(p.pos, want[n].pos) || !slices.Equal(p.vel, want[n].vel) {
				t.Fatal("different refinement")
			}
		}
		n++
	})
	if n != 2 {
		t.Fatalf("found %d stretches", n)
	}
}

func TestMapPathMatchesDetailed(t *testing.T) {
	var pts []flights.Point
	for _, base := range []float64{1.7e9 + 0.272, 1.7e9 + 90.213} {
		for i, d := range []float64{0, .17, 5.7, 13.4, 21.321} {
			pts = append(pts, flights.Point{T: base + d, Lat: 40 + d/10000, Lon: -73 + float64(i)/2000, VE: 120, VN: float32(90 - 40*i), Alt: float32(900 - 10*i)})
		}
	}
	detailed := Paths(pts)
	compact := MapPaths(pts)
	if len(compact) != 2 {
		t.Fatal("gap lost")
	}
	for i, p := range compact {
		q := detailed[i]
		if p.Start != q.Start || p.End() != q.End() {
			t.Fatal("changed interval")
		}
		for at := p.Start - 1; at < p.End()+1; at += .077 {
			x, v := p.At(at)
			y, u := q.At(at)
			if x != y || u != v || !p.Near(p.Frame.LatLon(x.X, x.Y), .001) {
				t.Fatalf("changed map sample %v: %v vs %v", at, x, y)
			}
		}
	}
}
