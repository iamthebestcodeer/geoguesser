package solver

import (
	"context"
	"errors"
	"math"
	"slices"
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
	a, err := Solve(context.Background(), heardAt(near, center), 0, append(decoys, near...), geo.FlatTerrain(), still, nil)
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

// With the time stated 45 seconds wrong, the place and the time are both found.
func TestSolveWide(t *testing.T) {
	near := []flights.Track{leg(1, 1000, 0, 0, 55, 30), leg(2, 0, -1500, 70, 65, 60), leg(3, -1200, 500, 160, 48, 90)}
	decoys := []flights.Track{leg(4, 20000, 9000, 200, 60, 40), leg(5, -30000, 12000, 95, 50, 85)}
	clip := heardAt(near, center)
	clip.Start += 45
	a, err := SolveWide(context.Background(), clip, 60, append(decoys, near...), geo.Region, geo.FlatTerrain(), still, still, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := geo.Distance(a.Spot, center); d > 150 || math.Abs(a.Clock+45) > 1.5 || a.Flights() != 3 {
		t.Errorf("%.0f m off, clock %+.1f s, want -45: %+v", d, a.Clock, a)
	}
}

// One flight says nothing of the time, so the one stated is taken.
func TestSolveOneByStatedTime(t *testing.T) {
	one := []flights.Track{leg(1, 1200, 0, 0, 60, 60)}
	a, err := Solve(context.Background(), heardAt(one, center), 40, one, geo.FlatTerrain(), still, nil)
	if err != nil {
		t.Fatal(err)
	}
	best := math.Inf(1)
	for _, g := range append([]Guess{a.Guess}, a.Others...) {
		best = min(best, geo.Distance(g.Spot, center))
	}
	if best > 200 || !a.ByStatedTime() {
		t.Errorf("%.0f m off, by the time stated %v: %+v", best, a.ByStatedTime(), a)
	}
}

// One straight flight sounds the same from both sides: one of the answers must
// be the spot.
func TestSolveMirrored(t *testing.T) {
	one := []flights.Track{leg(1, 1200, 0, 0, 60, 60)}
	a, err := Solve(context.Background(), heardAt(one, center), 0, one, geo.FlatTerrain(), still, nil)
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
	if a, err := Solve(context.Background(), quiet, 0, []flights.Track{leg(1, 1000, 0, 0, 55, 40)}, geo.FlatTerrain(), still, nil); !errors.Is(err, ErrNothing) {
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
	a, err := Solve(context.Background(), clip, 0, []flights.Track{jet, leg(2, 20000, 9000, 200, 60, 40)}, geo.FlatTerrain(), still, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := geo.Distance(a.Spot, center); d > 150 {
		t.Errorf("%.0f m off: %+v", d, a)
	}
}

// Inside a home, among its hums, fans and voices, two passing propellers are
// still enough.
func TestSolveIndoors(t *testing.T) {
	near := []flights.Track{leg(1, 1000, 0, 0, 55, 40), leg(2, 0, -1500, 70, 65, 85)}
	var src []sound.Source
	for i, t := range near {
		src = append(src, sound.Source{Path: sound.Paths(t.Points)[0], Pitch: 80 + 17*float64(i), Gain: 1, Air: still(center, 0)})
	}
	clip := sound.SynthesizeIndoors(src, func(p *sound.Path) sound.Vec {
		x, y := p.Frame.XY(center)
		return sound.Vec{X: x, Y: y, Z: 1.5}
	}, 1.7e9, 120, 9, 3)
	a, err := Solve(context.Background(), clip, 0, append(near, leg(3, 20000, 9000, 200, 60, 40)), geo.FlatTerrain(), still, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := geo.Distance(a.Spot, center); d > 100 || a.Doubtful() {
		t.Errorf("%.0f m off, doubtful %v: %+v", d, a.Doubtful(), a)
	}
}

// Many faint matches must not pass for one clear one. The figures are from real
// recordings.
func TestDoubtful(t *testing.T) {
	for _, c := range []struct {
		name               string
		score, clear, next float64
		want               bool
	}{
		{"an hour in a room with nothing near, six faint matches", 23, 2.8, 22, true},
		{"the same hour against the wrong flights", 24.1, 10.5, 23, true},
		{"a jet, placed 285 m off", 14.9, 9.4, 9.5, false},
		{"a propeller, placed 80 m off", 24.6, 20.3, 23.5, false},
	} {
		a := Answer{Guess: Guess{Score: c.score, Clear: c.clear}, Others: []Guess{{Score: c.next}}}
		if a.Doubtful() != c.want {
			t.Errorf("%s: doubtful %v", c.name, !c.want)
		}
	}
}

// Of a long recording, the part with an aircraft in it is found.
func TestBusiest(t *testing.T) {
	quiet := sound.Synthesize(nil, nil, 1.7e9, 1500, 3, 9)
	pass := heardAt([]flights.Track{leg(1, 700, 0, 0, 55, 60)}, center)
	copy(quiet.Samples[1100*quiet.Rate:], pass.Samples) // nearest at about 1160 s
	from, ok, err := Busiest(context.Background(), quiet, 300, func(float64) {})
	if err != nil || !ok || from > 1130 || from+300 < 1190 {
		t.Errorf("begins at %.0f s, %v, %v", from, ok, err)
	}
}

// A second flight crossing the detection threshold must not give the spot
// a sudden lead over a slightly stronger single-flight match.
func TestMarginalSecondFlight(t *testing.T) {
	tracks := []flights.Track{leg(1, 800, 0, 0, 55, 40), leg(2, 0, -2000, 70, 65, 85)}
	clip := heardAt(tracks, center)
	spec := sound.Analyze(clip)
	r := sheets{spec.Ridge(sound.Hum, 0), spec.Ridge(sound.Tone, 0)}
	s := search{start: spec.Start, frames: len(spec.Frames), terrain: geo.FlatTerrain(), detectHum: leastDetect}
	for _, track := range tracks {
		s.fly(track, sound.Paths(track.Points)[0], clip, still)
	}
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	_, both := s.judge(r, center, &b)
	if len(both) != 2 || both[0].score <= both[1].score {
		t.Fatalf("expected two distinct matches, got %+v", both)
	}
	// Put the weaker match just above the noise floor.
	s.detectHum = both[1].score - 0.125
	got, matches := s.judge(r, center, &b)
	primary := float64(both[0].score - s.detectHum/2)
	if len(matches) != 2 || got <= primary || got >= primary+1 {
		t.Fatalf("second match added %v to %v, matches %+v", got-primary, primary, matches)
	}
}

func TestMatchScore(t *testing.T) {
	for _, c := range []struct{ raw, first, additional float32 }{
		{6, 3, 0},
		{7, 4, 2},
		{9, 6, 6},
		{20, 17, 17},
	} {
		if first, more := matchScore(c.raw, 6, true), matchScore(c.raw, 6, false); first != c.first || more != c.additional {
			t.Errorf("score %v gave %v first and %v additional, want %v and %v", c.raw, first, more, c.first, c.additional)
		}
	}
}

// Two equally bright lines follow the same Doppler shift. One is visible
// only through the closest part of the pass, the other in the much longer
// tails. The distant frames together used to win just by lasting longer.
func TestClosestPartOfPassOutweighsDistantTails(t *testing.T) {
	const n = 240
	track := leg(1, 0, 0, 0, 60, 60)
	f := flight{path: sound.Paths(track.Points)[0], air: still(center, 0)}
	s := search{start: 1.7e9, frames: n, terrain: geo.FlatTerrain()}
	b := buffers{make([]sound.Heard, n), make([]float32, n), make([]float32, sound.Pitches)}
	near, ok := s.hearFrames(sound.FrameHop, n, &f, center, &b)
	if !ok {
		t.Fatal("missing flyover")
	}
	spec := sound.Spectrogram{Frames: make([][]float32, n)}
	for i, h := range b.heard {
		row := make([]float32, 2048)
		hz := 120.0
		if h.Distance < math.Sqrt(3)*near {
			hz = 85
		}
		k := int(hz * h.Shift / sound.BinWidth)
		for j := k - 1; j <= k+2; j++ {
			row[j] = 5
		}
		spec.Frames[i] = row
	}
	_, pitch := spec.Ridge(sound.Hum, 0).Match(b.heard, b.weight, b.acc)
	if hz := sound.Hum.Hz(pitch); math.Abs(hz-85) > 1 {
		t.Fatalf("matched %.1f Hz, want the 85 Hz line at closest approach", hz)
	}
}

// Start between the points of the 25 m grid. On a clean pass the final
// refinement should also resolve smaller along-track offsets.
func TestSinglePassFineResolution(t *testing.T) {
	track := leg(1, 0, 0, 0, 60, 60)
	clip := heardAt([]flights.Track{track}, center)
	spec := sound.Analyze(clip)
	r := sheets{spec.Ridge(sound.Hum, 0), spec.Ridge(sound.Tone, 0)}
	s := search{start: spec.Start, frames: len(spec.Frames), terrain: geo.FlatTerrain(), detectHum: leastDetect}
	s.fly(track, sound.Paths(track.Points)[0], clip, still)
	b := buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	start := geo.NewFrame(center).LatLon(0, 10)
	g := s.refine(r, start, &b)
	_, along := geo.NewFrame(center).XY(g.Spot)
	if g.Flights() != 1 || math.Abs(along) > 5 {
		t.Fatalf("matched %d flights, %.1f m along track from the listener", g.Flights(), along)
	}
}

func TestGridVisitsEachDiscInOrder(t *testing.T) {
	track := leg(1, 0, 0, 130, 135, 60)
	path := sound.Paths(track.Points)[0]
	s := search{start: path.Start + 20, frames: 240}
	for _, tone := range []bool{false, true} {
		grid := coarseGrid
		if tone {
			grid = toneGrid
		}
		r := int(reach / grid)
		var got, want [][2]float64
		s.grid(&flight{path: path, tone: tone}, func(x, y float64) { got = append(got, [2]float64{x, y}) })
		seen := map[[2]int]bool{}
		for at := path.Start; at <= s.start+float64(s.frames)*sound.FrameHop; at += 2 {
			p, _ := path.At(at)
			for y := -r; y <= r; y++ {
				for x := -r; x <= r; x++ {
					key := [2]int{int(math.Round(p.X/grid)) + x, int(math.Round(p.Y/grid)) + y}
					if x*x+y*y <= r*r && !seen[key] {
						seen[key] = true
						want = append(want, [2]float64{float64(key[0]) * grid, float64(key[1]) * grid})
					}
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("grid %v mismatch: got %d cells, want %d", grid, len(got), len(want))
		}
	}
}

func TestScanBetweenGridSamples(t *testing.T) {
	// The listener is halfway between initial samples on both axes.
	track := leg(1, 0, 0, 0, 55, 60)
	path := sound.Paths(track.Points)[0]
	at := path.Frame.LatLon(-coarseGrid, coarseGrid)
	rec := Recording{Clip: heardAt([]flights.Track{track}, at)}
	rec.measure()
	s := search{start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: geo.FlatTerrain()}
	s.fly(track, path, rec.Clip, still)
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}
	all := 0
	s.grid(&s.flights[0], func(x, y float64) { all++ })
	leads, tried := s.scan(context.Background(), rec.coarse, bufs, nil, func(float64) {})
	if tried >= all || !slices.ContainsFunc(leads, func(l lead) bool { return geo.Distance(l.at, at) < coarseGrid*1.5 }) {
		t.Fatalf("tried %d of %d, leads %v", tried, all, leads)
	}
}

// Refinement must respect the same interval as the initial search, even
// when a better explanation would be just outside it.
func TestClockLimit(t *testing.T) {
	tracks := []flights.Track{leg(1, 1000, 0, 0, 55, 30), leg(2, 0, -1500, 70, 65, 60), leg(3, -1200, 500, 160, 48, 90)}
	clip := heardAt(tracks, center)
	clip.Start += 6
	a, err := Solve(context.Background(), clip, 5, tracks, geo.FlatTerrain(), still, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range append([]Guess{a.Guess}, a.Others...) {
		if math.Abs(g.Clock) > 5 {
			t.Fatalf("clock outside requested interval: %v", g.Clock)
		}
	}
}

func TestClimbVisitsExactSpotOnce(t *testing.T) {
	seen := make(map[geo.LatLon]bool)
	// A flat peak east of the start tests both repeat visits and tie order.
	east := geo.NewFrame(center).LatLon(100, 0)
	further := geo.NewFrame(center).LatLon(200, 0)
	at, score := climb(center, []float64{100, 50, 25}, func(p geo.LatLon) float32 {
		if seen[p] {
			t.Fatalf("scored %v twice", p)
		}
		seen[p] = true
		if p == east || p == further {
			return 1
		}
		return 0
	})
	if at != east || score != 1 || !seen[further] {
		t.Fatalf("got %v score %g, want first tied peak %v", at, score, east)
	}
}

func TestWideClockIndex(t *testing.T) {
	const n = 2*clocksPerBucket + 3
	s := search{start: 1.7e9, frames: 80}
	clock := func(i int) float64 { return min(128.375, max(-128.375, float64(i-n/2)*clockStep)) }
	for _, offset := range []float64{-270, -168, -60, -.1, 0, 40, 120, 168.375, 170} {
		tr := leg(uint32(len(s.flights)+1), 100, 0, 0, 55, 0)
		tr.Points = tr.Points[:4]
		for i := range tr.Points {
			tr.Points[i].T = s.start + offset + float64(i)*4
		}
		s.addCoarse([]flights.Track{tr}, sound.Clip{Start: s.start, Rate: 8000}, still)
	}
	bins := s.ballotIndex(n, clock)
	for i := range n {
		start := s.start + clock(i)
		for k, f := range s.flights {
			if f.path.End() >= start-Before && f.path.Start <= start+40 && !slices.Contains(bins[i/clocksPerBucket], k) {
				t.Fatalf("lost flight %d at clock %g", k, clock(i))
			}
		}
	}
}
