package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"
	"sync/atomic"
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
	overlay pinOverlay
	prefs   preferences
	store   *flights.Store
	dir     string // where the last recording is kept; empty to not keep it
	terrain *geo.Terrain
	tiles   *tiles
	weather *weather.Weather // nil until fetched
	ui      *ui.Context

	phase   *ui.Signal[phase]
	level   *ui.Signal[int]
	feed    *ui.Signal[string]
	message *ui.Signal[string]
	mics    *ui.Signal[[]audiocapture.Device]
	mic     *ui.Signal[string] // ID of the chosen one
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

	opened  *ui.Signal[string]    // the file whose time is being asked for; empty if none
	when    *ui.Signal[time.Time] // when it is thought to have been recorded
	seconds *ui.Signal[float64]   // of that time
	hour    *ui.Signal[string]    // which hour of a longer file to search: clearestHour or chosenHour
	begin   *ui.Signal[float64]   // minutes into the file that chosenHour starts at
	how     *ui.Signal[string]    // how sure of it: a name in sureness
	where   *ui.Signal[string]    // where to look: nearHere or anywhere

	file    string // the name of the opened file the round is of; empty for others
	from    string // what the time first shown was taken from
	clip    sound.Clip
	round   *game.Round
	planes  []plane
	sky     *weather.Weather // of the round's day, if not the window's
	skies   *weather.World   // of a round from anywhere
	heard   []heard          // the curves of what the solver recognized, at its spot
	hum     *sound.Ridges
	tone    *sound.Ridges
	passed  []pass // what came by the player's own recording, once its spot is known
	picture *ui.Bitmap
	player  *audio.Player
	answer  solver.Answer
	failure error
	cancel  context.CancelFunc   // ends the solver or the recording
	backend audiocapture.Backend // nil for MyGo's own
	wall    func() time.Time     // the clock recordings are stamped with
	awake   func() func()        // keeps the computer from sleeping until the result is called
	choose  func() (string, error)
	copy    func(string)           // to the clipboard
	find    finder                 // the solver
	copied  *ui.Signal[geo.LatLon] // the place last copied
}

// heard is a flight the solver recognized.
type heard struct {
	name string
	fit
}

// plane is an aircraft of the round.
type plane struct {
	track flights.Track
	kind  flights.Kind
	paths []sound.MapPath
}

func newApp(store *flights.Store) *app {
	return &app{
		prefs:   defaults(),
		store:   store,
		wall:    time.Now,
		awake:   func() func() { return func() {} },
		phase:   ui.NewSignal(idle),
		level:   ui.NewSignal(int(game.Easy)),
		feed:    ui.NewSignal("Connecting to the flight feed"),
		message: ui.NewSignal(""),
		air:     ui.NewSignal(""),
		mics:    ui.NewSignalFunc([]audiocapture.Device(nil), slices.Equal),
		mic:     ui.NewSignal(""),
		ready:   ui.NewSignal(false),
		camera:  ui.NewSignal(home),
		pin:     ui.NewSignal(geo.LatLon{}),
		find:    find,
		copied:  ui.NewSignal(geo.LatLon{}),
		picked:  ui.NewSignal(uint32(0)),
		cursor:  ui.NewSignal(0.0),
		playing: ui.NewSignal(false),
		solving: ui.NewSignal(0.0),
		redraw:  ui.NewSignal(0),
		total:   ui.NewSignal(0),
		rounds:  ui.NewSignal(0),
		opened:  ui.NewSignal(""),
		when:    ui.NewSignal(time.Time{}),
		seconds: ui.NewSignal(0.0),
		hour:    ui.NewSignal(clearestHour),
		begin:   ui.NewSignal(0.0),
		how:     ui.NewSignal(defaults().Timing),
		where:   ui.NewSignal(nearHere),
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
	a.dir = dir
	if dir != "" {
		a.applyPrefs(readPrefs(dir))
		sound.LimitWorkers([...]int{0, 4, 1}[a.prefs.Workers])
	}
	a.awake = func() func() { return mygo.Power.KeepAwake("Recording passing aircraft", false) }
	a.backend = newBackend()
	a.choose = chooseFile
	a.copy = mygo.Clipboard.WriteText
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
				go a.followMicrophones(ctx)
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
	a.round, a.planes, a.hum, a.tone, a.passed, a.picture = nil, nil, nil, nil, nil, nil
	a.sky, a.skies, a.heard, a.file = nil, nil, nil, ""
	a.overlay = pinOverlay{}
	a.answer, a.failure = solver.Answer{}, nil
	a.pin.Set(geo.LatLon{})
	a.copied.Set(geo.LatLon{})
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
	a.showRound(r, measureClip(r.Clip))
}

type measuredClip struct {
	rec       *solver.Recording
	hum, tone *sound.Ridges
	img       *image.RGBA
	elapsed   time.Duration
}

func measureClip(clip sound.Clip) measuredClip {
	began := time.Now()
	rec := &solver.Recording{Clip: clip}
	spec, hum, tone := rec.Prepare()
	measured := time.Since(began)
	return measuredClip{rec, hum, tone, spectrogramImage(spec), measured}
}

func (a *app) showRound(r game.Round, m measuredClip) {
	planes := planesOf(r.Tracks)
	a.post(func() {
		a.round, a.planes, a.hum, a.tone, a.picture = &r, planes, m.hum, m.tone, ui.NewBitmap(m.img)
		a.player = audio.NewSound(r.Clip.Rate, 1, r.Clip.Samples).NewPlayer()
		a.phase.Set(guessing)
		if r.Known {
			a.camera.Set(home)
		}
		a.changed()
		a.solve(r, m.rec, m.elapsed)
	})
}

func (a *app) solve(r game.Round, rec *solver.Recording, measured time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	terrain, air := a.terrain, a.roundWeather().Air
	if !r.World && a.sky != nil && !r.Known {
		sky, dir := a.sky, a.dir
		rec.TurnAir = func(ctx context.Context, p geo.LatLon, t float64) *sound.Air { return sky.RegionalWind(ctx, dir, p, t) }
	}
	if r.World {
		air = a.skies.Air
	}
	planes, hum, tone := a.planes, a.hum, a.tone
	go func() {
		// Worker callbacks can outpace the event loop, particularly when
		// checking many clocks. Post at most once per displayed percent.
		var shown atomic.Int32
		progress := func(f float64) {
			next := int32(min(f, 0.99) * 100)
			for {
				old := shown.Load()
				if next <= old {
					return
				}
				if shown.CompareAndSwap(old, next) {
					break
				}
			}
			a.post(func() {
				if ctx.Err() == nil {
					a.solving.Update(func(v float64) float64 { return max(v, min(f, 0.99)) })
				}
			})
		}
		ans, tracks, err := a.find(ctx, r, places{terrain, air, rec}, progress)
		ans.Took += measured
		if tracks != nil {
			planes = planesOf(tracks)
		}
		// Copies, for what is on screen still goes by the time first given.
		h, t := *hum, *tone
		var curves []heard
		if err == nil {
			h.Start += ans.Clock
			t.Start += ans.Clock
			above := air(ans.Spot, r.Clip.Start+ans.Clock+r.Clip.Duration()/2)
			for _, m := range ans.Matches {
				for _, p := range planes {
					if p.track.Hex != m.Hex || slices.ContainsFunc(curves, func(c heard) bool { return c.name == m.Name }) {
						continue
					}
					if f, ok := fitPlane(p, ans.Spot, terrain, above, &h, &t); ok {
						f.pitch = m.Pitch
						curves = append(curves, heard{m.Name, f})
					}
				}
			}
		}
		a.post(func() {
			if ctx.Err() != nil {
				return // another round began
			}
			a.answer, a.failure = ans, err
			if err == nil {
				a.round.Clip.Start += ans.Clock
				a.hum, a.tone, a.heard, a.planes = &h, &t, curves, planes
			}
			a.solving.Set(1)
			if !r.Known && err == nil {
				spots := []geo.LatLon{ans.Spot}
				for _, g := range ans.Rivals() {
					spots = append(spots, g.Spot)
				}
				a.camera.Set(frameAll(spots))
			}
			a.changed()
		})
	}()
}

// roundWeather is the weather of the round's day.
func (a *app) roundWeather() *weather.Weather {
	if a.sky != nil {
		return a.sky
	}
	return a.weather
}

// guess settles the round with the pin.
func (a *app) guess() {
	pin := a.pin.Peek()
	if a.round == nil || pin == (geo.LatLon{}) || a.phase.Peek() != guessing {
		return
	}
	if !a.round.Known { // the player's own recording: the pin is the truth
		a.round.Spot = pin
		a.passed = passing(a.planes, pin, a.terrain, a.airOver(pin), a.hum, a.tone)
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
	maxRecord  = time.Hour
	longestGap = 5.0 // seconds without sound before a recording ends
	silent     = -95 // dB; even a quiet room on a poor microphone gives more
)

// followMicrophones keeps up with microphones being plugged in and muted.
func (a *app) followMicrophones(ctx context.Context) {
	for {
		found := a.microphones()
		a.post(func() { a.setMicrophones(found) })
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (a *app) microphones() []audiocapture.Device {
	list := audiocapture.Devices
	if a.backend != nil {
		list = a.backend.Devices
	}
	all, _ := list() // on failure there is nothing to choose from, which shows
	return slices.DeleteFunc(all, func(d audiocapture.Device) bool { return d.Kind != audiocapture.KindMicrophone })
}

func (a *app) setMicrophones(found []audiocapture.Device) {
	a.mics.Set(found)
	if len(found) > 0 && !slices.ContainsFunc(found, func(d audiocapture.Device) bool { return d.ID == a.mic.Peek() }) {
		best := max(0, slices.IndexFunc(found, func(d audiocapture.Device) bool { return d.IsDefault }))
		a.mic.Set(found[best].ID)
	}
}

// record listens through the microphone until stopped.
func (a *app) record() {
	a.clear()
	a.phase.Set(recording)
	ctx, cancel := context.WithTimeout(context.Background(), maxRecord)
	a.cancel = cancel
	mic, name := a.mic.Peek(), ""
	for _, m := range a.mics.Peek() {
		if m.ID == mic {
			name = m.Name
		}
	}
	sleep := a.awake()
	go func() {
		defer cancel()
		clip, err := a.listen(ctx, mic)
		sleep()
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
		if a.dir != "" {
			if err := saveLast(a.dir, clip, name); err != nil {
				a.post(func() { a.message.Set("The recording could not be kept: " + err.Error()) })
			}
		}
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

func (a *app) listen(ctx context.Context, mic string) (sound.Clip, error) {
	format := audiocapture.Format{SampleRate: recordRate, Channels: 1}
	// No high-pass, gate or gain: the hum is quiet, low and what matters.
	rec, err := audiocapture.Open(audiocapture.Options{Format: format, Backend: a.backend, DeviceID: mic, BufferDuration: time.Minute})
	if err != nil {
		return sound.Clip{}, err
	}
	defer rec.Close()
	if err := rec.Start(); err != nil {
		return sound.Clip{}, err
	}
	clip := sound.Clip{Rate: recordRate}
	buf := make([]float32, recordRate/10)
	shown, last := -1, 0.0
	for {
		n, err := rec.ReadFloat32(ctx, buf)
		if n > 0 {
			now := float64(a.wall().UnixMilli()) / 1000
			if clip.Samples == nil {
				clip.Start = now - float64(n)/recordRate
			} else if now-last > longestGap {
				return clip, nil // the computer slept, and what follows would be out of time
			}
			last = now
			clip.Samples = append(clip.Samples, buf[:n]...)
			if s := len(clip.Samples) / recordRate; s != shown {
				shown = s
				level := rec.Level().RMSDB
				a.post(func() {
					if a.phase.Peek() == recording {
						text := fmt.Sprintf("%d:%02d recorded, level %.0f dB", s/60, s%60, level)
						if level < silent {
							text = fmt.Sprintf("%d:%02d recorded, but the microphone gives only silence. It may be muted.", s/60, s%60)
						}
						a.message.Set(text)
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
	lowShown  = 40.0  // Hz
	highShown = 600.0 // jets whine up there
	pooled    = 2     // bins to a row of the picture
)

// spectrogramImage colors how far each frequency stands out.
func spectrogramImage(s *sound.Spectrogram) *image.RGBA {
	lo, hi := int(math.Round(lowShown/sound.BinWidth)), int(math.Round(highShown/sound.BinWidth))
	img := image.NewRGBA(image.Rect(0, 0, max(1, len(s.Frames)), (hi-lo)/pooled))
	ramp := []color.RGBA{{12, 16, 24, 255}, {24, 40, 62, 255}, {52, 92, 120, 255}, {150, 178, 168, 255}, {255, 236, 190, 255}}
	for x, f := range s.Frames {
		for y := range (hi - lo) / pooled {
			b := lo + y*pooled
			v := float64(slices.Max(f[b:b+pooled])+0.3) / 4.2 * float64(len(ramp)-1)
			v = min(max(v, 0), float64(len(ramp)-1)-1e-6)
			i, g := int(v), v-math.Floor(v)
			c, d := ramp[i], ramp[i+1]
			m := func(p, q uint8) uint8 { return uint8(float64(p)*(1-g) + float64(q)*g) }
			img.SetRGBA(x, (hi-lo)/pooled-1-y, color.RGBA{m(c.R, d.R), m(c.G, d.G), m(c.B, d.B), 255})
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
	tone  bool // without harmonics
}

// Only the cursor moves during playback. The selected flight's complete
// curve remains valid until the pin, weather or measured tracks change.
// New tracks and clock corrections always arrive with new ridge pointers.
type pinOverlay struct {
	pin     geo.LatLon
	hex     uint32
	hum     *sound.Ridges
	weather *weather.Weather
	curve   fit
}

func (a *app) fit(pin geo.LatLon, hex uint32) (fit, bool) {
	if a.round == nil || a.terrain == nil || hex == 0 || pin == (geo.LatLon{}) {
		return fit{}, false
	}
	wx := a.roundWeather()
	if a.skies != nil {
		wx = a.skies.Known(pin)
	}
	saved := &a.overlay
	if saved.hex == hex && saved.pin == pin && saved.hum == a.hum && saved.weather == wx {
		return saved.curve, saved.curve.heard != nil
	}
	p, ok := a.plane(hex)
	if !ok {
		return fit{}, false
	}
	air := wx.Air(pin, a.round.Clip.Start+a.round.Clip.Duration()/2)
	curve, ok := fitPlane(p, pin, a.terrain, air, a.hum, a.tone)
	a.overlay = pinOverlay{pin, hex, a.hum, wx, curve}
	return curve, ok
}

func (a *app) airOver(at geo.LatLon) *sound.Air {
	if a.skies != nil {
		return a.skies.Known(at).Air(at, a.round.Clip.Start+a.round.Clip.Duration()/2)
	}
	return a.roundWeather().Air(at, a.round.Clip.Start+a.round.Clip.Duration()/2)
}

func fitPlane(p plane, at geo.LatLon, terrain *geo.Terrain, air *sound.Air, hum, tone *sound.Ridges) (fit, bool) {
	ridges, band := hum, sound.Hum
	if p.kind == flights.Jet {
		ridges, band = tone, sound.Tone
	}
	n := len(ridges.Frames)
	weight, acc := make([]float32, n), make([]float32, sound.Pitches)
	var best fit
	for _, route := range p.paths {
		path := route.Detailed()
		x, y := path.Frame.XY(at)
		h := make([]sound.Heard, n)
		path.Hear(sound.Vec{X: x, Y: y, Z: terrain.Elevation(at) + 1.5}, ridges.Start, sound.FrameHop, air, h)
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
		if s, k := ridges.Match(h, weight, acc); best.heard == nil || float64(s) > best.score {
			best = fit{h, band.Hz(k), float64(s), band == sound.Tone}
		}
	}
	return best, best.heard != nil
}
