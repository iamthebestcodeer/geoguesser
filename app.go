package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/plugins/audiocapture"
	"github.com/egoist/mygo/ui"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
	"geoguesser/internal/weather"
)

type phase int

const (
	idle phase = iota
	preparing
	guessing
	revealed
	recording
)

// app is the window's state. Signals and plain fields alike are touched only
// on the UI thread; other goroutines go through post.
type app struct {
	store   *flights.Store
	terrain *geo.Terrain
	tiles   *tiles
	weather *weather.Weather // nil until fetched
	ui      *ui.Context

	phase   *ui.Signal[phase]
	level   *ui.Signal[int]
	feed    *ui.Signal[string]
	message *ui.Signal[string]
	air     *ui.Signal[string] // what is wrong with the weather, if anything
	ready   *ui.Signal[bool]   // terrain is loaded
	camera  *ui.Signal[camera]
	pin     *ui.Signal[geo.LatLon] // zero while there is none
	picked  *ui.Signal[uint32]     // the aircraft chosen on the map
	cursor  *ui.Signal[float64]    // seconds into the clip
	playing *ui.Signal[bool]
	solving *ui.Signal[float64] // progress; 1 once done
	redraw  *ui.Signal[int]     // a tile or a round arrived
	total   *ui.Signal[int]
	rounds  *ui.Signal[int]

	round   *game.Round
	planes  []plane
	ridges  *sound.Ridges
	picture *ui.Bitmap
	player  *audio.Player
	answer  solver.Answer
	failure error
	cancel  context.CancelFunc // ends the solver or the recording
	backend audiocapture.Backend
}

// plane is an aircraft of the round.
type plane struct {
	track flights.Track
	kind  flights.Kind
	paths []*sound.Path
}

func newApp(store *flights.Store) *app {
	return &app{
		store:   store,
		phase:   ui.NewSignal(idle),
		level:   ui.NewSignal(int(game.Easy)),
		feed:    ui.NewSignal("Connecting to the flight feed"),
		message: ui.NewSignal(""),
		air:     ui.NewSignal(""),
		ready:   ui.NewSignal(false),
		camera:  ui.NewSignal(home),
		pin:     ui.NewSignal(geo.LatLon{}),
		picked:  ui.NewSignal(uint32(0)),
		cursor:  ui.NewSignal(0.0),
		playing: ui.NewSignal(false),
		solving: ui.NewSignal(0.0),
		redraw:  ui.NewSignal(0),
		total:   ui.NewSignal(0),
		rounds:  ui.NewSignal(0),
	}
}

func (a *app) post(fn func()) {
	if a.ui != nil {
		a.ui.Post(fn)
	}
}

func (a *app) changed() { a.redraw.Update(func(n int) int { return n + 1 }) }

func runApp() error {
	store, dir, err := openStore()
	if err != nil {
		return err
	}
	defer store.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	a := newApp(store)
	a.tiles = newTiles(dir, func() { a.post(a.changed) })
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title: "Geoguesser", Width: 1280, Height: 840, MinWidth: 960, MinHeight: 640,
			StateKey: "main",
			Content: ui.View(func() {
				a.ui = ui.Current()
				a.view()
				go a.collect(ctx)
				go a.loadTerrain(ctx, dir)
				go a.followWeather(ctx)
			}),
		})
	})
	return mygo.App.Run()
}

func (a *app) loadTerrain(ctx context.Context, dir string) {
	t, err := geo.LoadTerrain(ctx, dir)
	a.post(func() {
		if err != nil {
			a.message.Set("Could not load the terrain: " + err.Error())
			return
		}
		a.terrain = t
		a.ready.Set(true)
	})
}

// followWeather keeps the weather of the window up to date. Without it, the
// solver assumes the usual air of the season, and is less exact.
func (a *app) followWeather(ctx context.Context) {
	for {
		wait := time.Hour
		now := time.Now()
		w, err := weather.Fetch(ctx, now.Add(-flights.Window-time.Hour), now.Add(4*time.Hour))
		if err != nil {
			wait = 5 * time.Minute
		}
		a.post(func() {
			if err == nil {
				a.weather = w
				a.air.Set("")
			} else if a.weather == nil {
				a.air.Set("No weather data: answers will be less exact.")
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (a *app) collect(ctx context.Context) {
	err := flights.Collect(ctx, a.store, func(st flights.Status) {
		from, to := a.store.Span()
		text := "Flights: " + span(to.Sub(from)) + " of 6 h collected"
		if st.Err != nil {
			text = "Flight feed trouble, retrying: " + st.Err.Error()
		}
		a.post(func() { a.feed.Set(text) })
	})
	if err != nil {
		a.post(func() { a.feed.Set("Stopped collecting flights: " + err.Error()) })
	}
}

func span(d time.Duration) string {
	m := int(d.Minutes())
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

// clear drops the round on screen.
func (a *app) clear() {
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	if a.player != nil {
		a.player.Stop()
		a.player = nil
	}
	a.round, a.planes, a.ridges, a.picture = nil, nil, nil, nil
	a.answer, a.failure = solver.Answer{}, nil
	a.pin.Set(geo.LatLon{})
	a.picked.Set(0)
	a.cursor.Set(0)
	a.playing.Set(false)
	a.solving.Set(0)
	a.message.Set("")
	a.changed()
}

// newRound hides a spot and has the solver start on it.
func (a *app) newRound() {
	a.clear()
	a.phase.Set(preparing)
	level, terrain, wx := game.Level(a.level.Peek()), a.terrain, a.weather
	go func() {
		r, err := game.New(a.store, terrain, wx.Air, level, rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())))
		if err != nil {
			a.post(func() {
				a.phase.Set(idle)
				if errors.Is(err, game.ErrNoFlights) {
					a.message.Set("Too few propeller flights collected yet. A round needs about four minutes of them, and more in the quiet of night.")
				} else {
					a.message.Set(err.Error())
				}
			})
			return
		}
		a.open(r)
	}()
}

// open measures a round's recording and shows it. It runs off the UI thread.
func (a *app) open(r game.Round) {
	spec := sound.Analyze(r.Clip)
	ridges, img := spec.Ridge(0), spectrogramImage(spec)
	var planes []plane
	for _, t := range r.Tracks {
		planes = append(planes, plane{t, t.Meta.Kind(), sound.Paths(t.Points)})
	}
	a.post(func() {
		a.round, a.planes, a.ridges, a.picture = &r, planes, ridges, ui.NewBitmap(img)
		a.player = audio.NewSound(r.Clip.Rate, 1, r.Clip.Samples).NewPlayer()
		a.phase.Set(guessing)
		if r.Known {
			a.camera.Set(home)
		}
		a.changed()
		a.solve(r)
	})
}

func (a *app) solve(r game.Round) {
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	terrain, wx := a.terrain, a.weather
	go func() {
		ans, err := solver.Solve(ctx, r.Clip, r.Tracks, terrain, wx.Air, func(f float64) {
			a.post(func() {
				if ctx.Err() == nil {
					a.solving.Update(func(v float64) float64 { return max(v, min(f, 0.99)) })
				}
			})
		})
		a.post(func() {
			if ctx.Err() != nil {
				return // another round began
			}
			a.answer, a.failure = ans, err
			a.solving.Set(1)
			if !r.Known && err == nil {
				a.camera.Set(camera{ans.Spot, 12})
			}
			a.changed()
		})
	}()
}

// guess settles the round with the pin.
func (a *app) guess() {
	pin := a.pin.Peek()
	if a.round == nil || pin == (geo.LatLon{}) || a.phase.Peek() != guessing {
		return
	}
	if !a.round.Known { // the player's own recording: the pin is the truth
		a.round.Spot = pin
	} else {
		a.total.Update(func(n int) int { return n + game.Points(geo.Distance(pin, a.round.Spot)) })
		a.rounds.Update(func(n int) int { return n + 1 })
		a.camera.Set(frame(pin, a.round.Spot))
	}
	a.phase.Set(revealed)
	a.changed()
}

func (a *app) togglePlay() {
	if a.player == nil {
		return
	}
	if a.playing.Peek() {
		a.player.Pause()
		a.playing.Set(false)
		return
	}
	if a.cursor.Peek() >= a.round.Clip.Duration()-0.1 {
		a.cursor.Set(0)
	}
	a.player.Seek(time.Duration(a.cursor.Peek() * float64(time.Second)))
	a.player.Play()
	a.playing.Set(true)
	ui.OnFrame(func(ui.Frame) bool { return a.follow() })
}

// follow moves the cursor along with the sound, once a frame, and reports
// whether to go on.
func (a *app) follow() bool {
	if !a.playing.Peek() || a.player == nil {
		return false
	}
	if !a.player.Playing() {
		a.playing.Set(false)
		return false
	}
	a.cursor.Set(a.player.Position().Seconds())
	return true
}

func (a *app) scrub(t float64) {
	if a.round == nil {
		return
	}
	t = min(max(t, 0), a.round.Clip.Duration())
	a.cursor.Set(t)
	if a.playing.Peek() {
		a.player.Seek(time.Duration(t * float64(time.Second)))
	}
}

const (
	recordRate = 16000
	minRecord  = 30 * time.Second
	maxRecord  = 20 * time.Minute
)

// record listens through the microphone until stopped. Recordings are only
// ever made here, never loaded, so the app places its own user and no one else.
func (a *app) record() {
	a.clear()
	a.phase.Set(recording)
	ctx, cancel := context.WithTimeout(context.Background(), maxRecord)
	a.cancel = cancel
	go func() {
		defer cancel()
		clip, err := a.listen(ctx)
		if err == nil && clip.Duration() < minRecord.Seconds() {
			err = fmt.Errorf("record at least %d seconds, best with an aircraft passing", int(minRecord.Seconds()))
		}
		if err != nil {
			a.post(func() {
				a.phase.Set(idle)
				a.message.Set("Recording: " + err.Error())
			})
			return
		}
		a.post(func() { a.phase.Set(preparing) })
		// Reports of the last seconds are still coming in.
		end := clip.Start + clip.Duration()
		for range 10 {
			if _, to := a.store.Span(); float64(to.UnixMilli())/1000 > end+3 {
				break
			}
			time.Sleep(time.Second)
		}
		a.open(game.Round{Clip: clip, Tracks: a.store.Between(clip.Start-solver.Before, end+15)})
	}()
}

func (a *app) listen(ctx context.Context) (sound.Clip, error) {
	format := audiocapture.Format{SampleRate: recordRate, Channels: 1}
	// No high-pass, gate or gain: the hum is quiet, low and what matters.
	rec, err := audiocapture.Open(audiocapture.Options{Format: format, Backend: a.backend})
	if err != nil {
		return sound.Clip{}, err
	}
	defer rec.Close()
	if err := rec.Start(); err != nil {
		return sound.Clip{}, err
	}
	clip := sound.Clip{Rate: recordRate}
	buf := make([]float32, recordRate/10)
	shown := -1
	for {
		n, err := rec.ReadFloat32(ctx, buf)
		if n > 0 {
			if clip.Samples == nil {
				clip.Start = float64(time.Now().UnixMilli())/1000 - float64(n)/recordRate
			}
			clip.Samples = append(clip.Samples, buf[:n]...)
			if s := len(clip.Samples) / recordRate; s != shown {
				shown = s
				level := rec.Level().RMSDB
				a.post(func() {
					if a.phase.Peek() == recording {
						a.message.Set(fmt.Sprintf("%d:%02d recorded, level %.0f dB", s/60, s%60, level))
					}
				})
			}
		}
		if err != nil || ctx.Err() != nil {
			if len(clip.Samples) > 0 {
				return clip, nil // stopped, or the microphone went away
			}
			if err == nil {
				err = errors.New("stopped before any sound arrived")
			}
			return clip, err
		}
	}
}

func (a *app) stopRecording() {
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
}

const (
	lowShown  = 40.0 // Hz
	highShown = 340.0
)

// spectrogramImage colors how far each frequency stands out.
func spectrogramImage(s *sound.Spectrogram) *image.RGBA {
	lo, hi := int(math.Round(lowShown/sound.BinWidth)), int(math.Round(highShown/sound.BinWidth))
	img := image.NewRGBA(image.Rect(0, 0, max(1, len(s.Frames)), hi-lo))
	ramp := []color.RGBA{{12, 16, 24, 255}, {24, 40, 62, 255}, {52, 92, 120, 255}, {150, 178, 168, 255}, {255, 236, 190, 255}}
	for x, f := range s.Frames {
		for b := lo; b < hi; b++ {
			v := float64(f[b]+0.8) / 4.2 * float64(len(ramp)-1)
			v = min(max(v, 0), float64(len(ramp)-1)-1e-6)
			i, g := int(v), v-math.Floor(v)
			c, d := ramp[i], ramp[i+1]
			m := func(p, q uint8) uint8 { return uint8(float64(p)*(1-g) + float64(q)*g) }
			img.SetRGBA(x, hi-1-b, color.RGBA{m(c.R, d.R), m(c.G, d.G), m(c.B, d.B), 255})
		}
	}
	return img
}

// fit is the chosen aircraft's curve as heard at the pin, laid over the
// recording at the pitch where it covers the most.
type fit struct {
	heard []sound.Heard
	pitch float64
	score float64
}

func (a *app) fit(pin geo.LatLon, hex uint32) (fit, bool) {
	if a.round == nil || a.terrain == nil || hex == 0 || pin == (geo.LatLon{}) {
		return fit{}, false
	}
	n := len(a.ridges.Frames)
	weight, acc := make([]float32, n), make([]float32, sound.Pitches)
	var best fit
	air := a.weather.Air(pin, a.round.Clip.Start+a.round.Clip.Duration()/2)
	for _, p := range a.planes {
		if p.track.Hex != hex {
			continue
		}
		for _, path := range p.paths {
			x, y := path.Frame.XY(pin)
			h := make([]sound.Heard, n)
			path.Hear(sound.Vec{X: x, Y: y, Z: a.terrain.Elevation(pin) + 1.5}, a.ridges.Start, sound.FrameHop, air, h)
			near := math.Inf(1)
			for _, v := range h {
				if v.OK {
					near = min(near, v.Distance)
				}
			}
			for i, v := range h {
				weight[i] = 0
				if v.OK {
					weight[i] = float32(near / v.Distance)
				}
			}
			if s, k := a.ridges.Match(h, weight, acc); best.heard == nil || float64(s) > best.score {
				best = fit{h, sound.PitchHz(k), float64(s)}
			}
		}
	}
	return best, best.heard != nil
}
