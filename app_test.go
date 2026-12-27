package main

import (
	"cmp"
	"context"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/audiocapture"
	"github.com/egoist/mygo/ui"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
	"geoguesser/internal/weather"
)

// traffic fills a store with light aircraft crossing the region, from five
// minutes ago to five from now.
func traffic(t *testing.T) *flights.Store {
	t.Helper()
	s, err := flights.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	f := geo.NewFrame(geo.LatLon{Lat: 40.6, Lon: -74.3})
	now := time.Now()
	begin := float64(now.Unix()) - 300
	for hex := range uint32(40) {
		x, y := rng.Float64()*50000-25000, rng.Float64()*50000-25000
		sin, cos := math.Sincos(rng.Float64() * 2 * math.Pi)
		v := 45 + 30*rng.Float64()
		var batch []flights.Sighting
		for at := 0.0; at <= 600; at += 4 {
			d := (at - 300) * v
			p := f.LatLon(x+sin*d, y+cos*d)
			batch = append(batch, flights.Sighting{Hex: hex + 1, Meta: flights.Meta{Type: "C172"}, Point: flights.Point{
				T: begin + at, Lat: p.Lat, Lon: p.Lon, Alt: 500, VE: float32(v * sin), VN: float32(v * cos)}})
		}
		if err := s.Add(now, batch); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(s.Close)
	return s
}

// told stands in for the solver, which has tests of its own: it says the round is
// from spot, with a clock that much off, by the two aircraft that came nearest.
func told(spot geo.LatLon, clock float64) finder {
	return func(_ context.Context, r game.Round, _ places, progress func(float64)) (solver.Answer, []flights.Track, error) {
		progress(0.5)
		near := map[uint32]float64{}
		for _, t := range r.Tracks {
			near[t.Hex] = math.Inf(1)
			for _, p := range t.Points {
				if at := p.T - r.Clip.Start - clock; at > 0 && at < r.Clip.Duration() {
					near[t.Hex] = min(near[t.Hex], geo.Distance(spot, geo.LatLon{Lat: p.Lat, Lon: p.Lon}))
				}
			}
		}
		by := slices.Clone(r.Tracks)
		slices.SortFunc(by, func(a, b flights.Track) int { return cmp.Compare(near[a.Hex], near[b.Hex]) })
		g := solver.Guess{Spot: spot, Clock: clock, Score: 80, Clear: 60}
		for _, t := range by[:2] {
			g.Matches = append(g.Matches, solver.Match{Hex: t.Hex, Name: t.Name(), Pitch: 80, Score: 40, Near: near[t.Hex]})
		}
		return solver.Answer{Guess: g, Slack: r.Slack}, nil, nil
	}
}

func start(t *testing.T, a *app) *ui.Tester {
	tt := ui.NewTester(func() { a.ui = ui.Current(); a.view() }, 1280, 840)
	t.Cleanup(tt.Close)
	a.ready.Set(true)
	tt.Frame()
	return tt
}

func waitFor(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		tt.Frame()
		if time.Now().After(end) {
			t.Fatalf("%s: still waiting, texts %q", what, tt.Texts())
		}
	}
	tt.Frame()
}

// shoot saves the window as a picture when SHOTS names a folder.
func shoot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("SHOTS")
	if dir == "" {
		return
	}
	for range 40 { // let map tiles arrive
		tt.Frame()
		tt.Image()
		time.Sleep(100 * time.Millisecond)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestRound(t *testing.T) {
	store, terrain := traffic(t), geo.FlatTerrain()
	if dir := os.Getenv("SHOTS"); dir != "" { // show the real thing
		var data string
		var err error
		if store, data, err = openStore(); err != nil {
			t.Fatal(err)
		}
		if terrain, err = geo.LoadTerrain(t.Context(), data); err != nil {
			t.Fatal(err)
		}
	}
	a := newApp(store)
	a.terrain = terrain
	a.find = func(ctx context.Context, r game.Round, sky places, progress func(float64)) (solver.Answer, []flights.Track, error) {
		return told(r.Spot, 0)(ctx, r, sky, progress)
	}
	if data := os.Getenv("SHOTS"); data != "" {
		real, _ := flights.DefaultDir()
		a.tiles = newTiles(real, func() { a.post(a.changed) })
	}
	tt := start(t, a)
	shoot(t, tt, "1-idle")

	// Flat test terrain counts as sea, so make the round by hand there.
	if os.Getenv("SHOTS") == "" {
		a.phase.Set(preparing)
		from, _ := store.Span()
		r := testRound(store, float64(from.Unix())+200)
		go a.open(r)
	} else if err := tt.Click("New round"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "round", func() bool { return a.phase.Peek() == guessing })

	if err := tt.Click("Guess here"); err == nil && a.phase.Peek() != guessing {
		t.Error("guessed without a pin")
	}
	waitFor(t, tt, "solver", func() bool { return a.solving.Peek() == 1 })
	if a.failure != nil {
		t.Fatal(a.failure)
	}

	// Choose the aircraft it recognized, by clicking it on the map.
	box, ok := tt.Find("Map")
	if !ok {
		t.Fatal("no map")
	}
	a.cursor.Set(75)
	a.camera.Set(camera{a.round.Spot, 12})
	tt.Frame()
	hex := a.answer.Matches[0].Hex
	p, _ := a.plane(hex)
	if at, _, ok := p.at(a.now()); ok {
		x, y := a.camera.Peek().toScreen(at, box)
		if box.Contains(ui.Point{X: x, Y: y}) {
			tt.ClickAt(ui.Point{X: x, Y: y})
			if a.picked.Peek() == 0 {
				t.Error("clicking an aircraft did not choose it")
			}
		}
	}
	a.picked.Set(hex)
	c := box.Center()
	tt.ClickAt(ui.Point{X: c.X + 60, Y: c.Y + 40})
	if d := geo.Distance(a.pin.Peek(), a.round.Spot); d < 500 || d > 3000 {
		t.Errorf("the pin landed %.0f m from the middle of the map", d)
	}
	tt.Frame()
	if f, ok := a.fit(a.pin.Peek(), hex); !ok || len(f.heard) == 0 {
		t.Error("no curve for the pin")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read outside any binding, at %v", u)
	}
	img := tt.Image()
	shows := func(box ui.Rect, c color.Color) (n int) {
		for y := int(box.Y); y < int(box.Y+box.H); y++ {
			for x := int(box.X); x < int(box.X+box.W); x++ {
				if color.RGBAModel.Convert(img.At(x, y)) == color.RGBAModel.Convert(c) {
					n++
				}
			}
		}
		return n
	}
	rec, _ := tt.Find("Recording")
	if n := shows(box, color.RGBA{255, 112, 96, 255}); n < 40 {
		t.Errorf("%d pixels of the pin on the map", n)
	}
	if n := shows(rec, color.RGBA{12, 16, 24, 255}); n > int(rec.W*rec.H)*9/10 {
		t.Error("the recording is not drawn")
	}
	shoot(t, tt, "2-guessing")

	if err := tt.Click("Guess here"); err != nil {
		t.Fatal(err)
	}
	if a.phase.Peek() != revealed || a.total.Peek() == 0 || !tt.HasText("of 5000 points") {
		t.Errorf("phase %v, %d points, texts %q", a.phase.Peek(), a.total.Peek(), tt.Texts())
	}
	shoot(t, tt, "3-revealed")
}

func testRound(store *flights.Store, at float64) game.Round {
	rng := rand.New(rand.NewPCG(5, 5))
	spot := geo.LatLon{Lat: 40.6, Lon: -74.3}
	tracks := store.Between(at-40, at+game.Length.Seconds()+15)
	// Making the sound of those too far to hear takes most of the time.
	near := slices.DeleteFunc(slices.Clone(tracks), func(t flights.Track) bool {
		return !slices.ContainsFunc(t.Points, func(p flights.Point) bool {
			return geo.Distance(spot, geo.LatLon{Lat: p.Lat, Lon: p.Lon}) < 5000
		})
	})
	r := game.Record(near, spot, at, geo.FlatTerrain(), (*weather.Weather)(nil).Air, game.Easy, rng)
	r.Tracks = tracks
	return r
}

func TestMapZoomKeepsPlace(t *testing.T) {
	a := newApp(traffic(t))
	tt := start(t, a)
	box, _ := tt.Find("Map")
	p := ui.Point{X: box.X + 200, Y: box.Y + 150}
	r := box
	before := a.camera.Peek().fromScreen(200, 150, r)
	tt.Scroll(p, 0, -200)
	after := a.camera.Peek().fromScreen(200, 150, r)
	if a.camera.Peek().zoom <= home.zoom {
		t.Error("did not zoom in")
	}
	if d := geo.Distance(before, after); d > 20 {
		t.Errorf("the place under the pointer moved %.0f m", d)
	}
	mid := a.camera.Peek().at
	tt.Drag(p, ui.Point{X: p.X + 100, Y: p.Y})
	if got := a.camera.Peek().at; got.Lon >= mid.Lon {
		t.Errorf("dragging right moved the map from %v to %v", mid, got)
	}
	if a.pin.Peek() != (geo.LatLon{}) {
		t.Error("dragging placed a pin")
	}
}

func TestRecordTooShort(t *testing.T) {
	a := newApp(traffic(t))
	a.terrain = geo.FlatTerrain()
	a.backend = audiocapture.NewToneBackend(100, 0.2, audiocapture.Format{SampleRate: recordRate, Channels: 1}, 2*recordRate, false)
	tt := start(t, a)
	if err := tt.Click("Record here"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "recording to end", func() bool { return a.phase.Peek() == idle })
	if !strings.Contains(a.message.Peek(), "at least 30 seconds") {
		t.Errorf("message %q", a.message.Peek())
	}
}

// The whole way of a real recording but for the solver: microphone, flights, and the
// player's own word for where it was.
func TestRecordOwn(t *testing.T) {
	store := traffic(t)
	a := newApp(store)
	a.terrain = geo.FlatTerrain()
	made := testRound(store, float64(time.Now().UnixMilli())/1000)
	a.backend = audiocapture.NewSliceBackend(audiocapture.Format{SampleRate: made.Clip.Rate, Channels: 1}, made.Clip.Samples)
	// It delivers all at once, so the clock has to stand still.
	a.wall = func() time.Time { return time.UnixMilli(int64(made.Clip.Start*1000) + 100) }
	a.dir = t.TempDir()
	a.find = told(made.Spot, -0.1)
	tt := start(t, a)
	if err := tt.Click("Record here"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "solver", func() bool { return a.solving.Peek() == 1 })
	if a.failure != nil {
		t.Fatal(a.failure)
	}
	a.pin.Set(made.Spot)
	tt.Frame()
	if err := tt.Click("I am here"); err != nil {
		t.Fatal(err)
	}
	if a.phase.Peek() != revealed || a.rounds.Peek() != 0 || !tt.HasText("Solver: ") {
		t.Errorf("phase %v, texts %q", a.phase.Peek(), tt.Texts())
	}
	shoot(t, tt, "5-own")
	// It tells what passed, and shows the curve of the one clicked.
	if len(a.passed) == 0 || a.passed[0].score < 14 || !tt.HasText("What passed you") {
		t.Fatalf("passed %+v, texts %q", a.passed, tt.Texts())
	}
	if err := tt.Click("Show " + a.passed[0].name); err != nil {
		t.Fatal(err)
	}
	if a.picked.Peek() != a.passed[0].hex {
		t.Errorf("picked %x", a.picked.Peek())
	}
	// The recording is kept as the computer's clock had it, but not where it was made.
	kept, _, err := loadLast(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	if start := a.round.Clip.Start - a.answer.Clock; math.Abs(kept.Start-start) > 0.001 || len(kept.Samples) != len(a.round.Clip.Samples) {
		t.Errorf("kept %d samples from %f, want %d from %f", len(kept.Samples), kept.Start, len(a.round.Clip.Samples), start)
	}
	if files, _ := os.ReadDir(lastDir(a.dir)); len(files) != 2 {
		t.Errorf("left %v", files)
	}
}

// A computer that sleeps leaves a hole; only what came before it is in time.
func TestRecordEndsAtGap(t *testing.T) {
	a := newApp(traffic(t))
	a.backend = audiocapture.NewToneBackend(100, 0.2, audiocapture.Format{SampleRate: recordRate, Channels: 1}, 60*recordRate, false)
	begin, reads := time.Now(), 0
	a.wall = func() time.Time {
		reads++
		if reads > 100 {
			return begin.Add(time.Hour)
		}
		return begin
	}
	clip, err := a.listen(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if d := clip.Duration(); d <= 0 || d > 10 {
		t.Errorf("kept %.1f s", d)
	}
}

// With nothing to hear, it says so instead of naming a spot.
func TestRecordNothing(t *testing.T) {
	store := traffic(t)
	a := newApp(store)
	a.terrain = geo.FlatTerrain()
	begin := float64(time.Now().UnixMilli()) / 1000
	noise := sound.Synthesize(nil, nil, begin, 150, 3, 5)
	a.backend = audiocapture.NewSliceBackend(audiocapture.Format{SampleRate: noise.Rate, Channels: 1}, noise.Samples)
	a.wall = func() time.Time { return time.UnixMilli(int64(begin*1000) + 100) }
	a.find = func(context.Context, game.Round, places, func(float64)) (solver.Answer, []flights.Track, error) {
		return solver.Answer{}, nil, solver.ErrNothing
	}
	tt := start(t, a)
	if err := tt.Click("Record here"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "solver", func() bool { return a.solving.Peek() == 1 })
	if a.failure == nil {
		t.Errorf("placed noise, score %.1f, others %+v", a.answer.Score, a.answer.Others)
	}
	a.pin.Set(geo.LatLon{Lat: 41.9, Lon: -72.1}) // far from all the traffic
	tt.Frame()
	if err := tt.Click("I am here"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	shoot(t, tt, "6-nothing")
	if !tt.HasText("No aircraft came within") || !tt.HasText("The solver could not place it.") || tt.HasText("km off") {
		t.Errorf("texts %q", tt.Texts())
	}
}

func overlayFixture() (*app, geo.LatLon) {
	a := newApp(nil)
	pin := geo.LatLon{Lat: 40.6, Lon: -74.3}
	track := flights.Track{Hex: 123, Meta: flights.Meta{Type: "C172"}}
	for i := -20; i <= 70; i += 2 {
		track.Points = append(track.Points, flights.Point{T: 1000 + float64(i), Lat: pin.Lat + float64(i)*.0005, Lon: pin.Lon, Alt: 750, VN: 55})
	}
	a.planes = planesOf([]flights.Track{track})
	a.round = &game.Round{Clip: sound.Clip{Start: 1000, Rate: 8000, Samples: make([]float32, 60*8000)}}
	a.terrain = geo.FlatTerrain()
	rec := solver.Recording{Clip: a.round.Clip}
	_, a.hum, a.tone = rec.Prepare()
	return a, pin
}

func TestPinOverlay(t *testing.T) {
	a, pin := overlayFixture()
	f, ok := a.fit(pin, 123)
	if !ok {
		t.Fatal("no fit")
	}
	a.cursor.Set(5)
	g, _ := a.fit(pin, 123)
	if &g.heard[0] != &f.heard[0] {
		t.Fatal("recomputed on playback")
	}
	pin.Lat += .001
	h, _ := a.fit(pin, 123)
	if &h.heard[0] == &g.heard[0] {
		t.Fatal("stale pin")
	}
	r := *a.hum
	r.Start++
	a.hum = &r
	j, _ := a.fit(pin, 123)
	if &j.heard[0] == &h.heard[0] {
		t.Fatal("stale recording")
	}
}

func BenchmarkPinOverlay(b *testing.B) {
	a, pin := overlayFixture()
	for _, recompute := range []bool{true, false} {
		name := "reuse"
		if recompute {
			name = "recompute"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if recompute {
					a.overlay = pinOverlay{}
				}
				a.fit(pin, 123)
			}
		})
	}
}

func TestFitMapHidesPracticeAnswer(t *testing.T) {
	a := newApp(nil)
	a.round = &game.Round{Known: true, Spot: geo.LatLon{Lat: 40.6, Lon: -74.2}}
	a.phase.Set(guessing)
	a.solving.Set(1)
	a.answer.Guess = solver.Guess{Spot: a.round.Spot, Matches: []solver.Match{{Hex: 123}}}
	a.camera.Set(camera{})
	a.fitMap()
	if a.camera.Peek() != home {
		t.Fatal("revealed a hidden spot")
	}
	a.phase.Set(revealed)
	a.fitMap()
	if a.camera.Peek().at != a.round.Spot {
		t.Fatal("missed revealed spot")
	}
}
