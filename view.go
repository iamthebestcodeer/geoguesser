package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/geo"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
)

var (
	ink    = s.RGBA(12, 21, 29, 255)
	panel  = s.RGBA(20, 36, 46, 255)
	line   = s.RGBA(52, 63, 81, 255)
	paper  = s.RGBA(233, 236, 240, 255)
	faint  = s.RGBA(152, 164, 181, 255)
	hum    = s.RGBA(255, 192, 94, 255)  // propellers, and the curve they make
	you    = s.RGBA(255, 112, 96, 255)  // the player's pin
	truth  = s.RGBA(116, 214, 150, 255) // where it really was
	robot  = s.RGBA(107, 202, 255, 255) // the solver
	shadow = s.RGBA(8, 11, 16, 190)

	root    = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(ink))
	bar     = s.Of(s.Width(s.Fill), s.Padding(12, 16), s.Gap(10), s.Align(s.Center))
	side    = s.Of(s.Width(334), s.NoShrink(true), s.Height(s.Fill), s.Padding(16), s.Gap(14), s.Background(panel))
	heading = s.Of(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(paper))
	body    = s.Of(s.FontSize(13), s.LineHeight(1.45), s.TextColor(faint))
	strong  = s.Of(s.FontSize(13), s.LineHeight(1.45), s.TextColor(paper))
)

func theme() *ui.Theme {
	t := ui.DarkTheme()
	t.Background, t.Surface, t.Border = ink, s.RGBA(38, 48, 64, 255), line
	t.Text, t.TextMuted = paper, faint
	t.Accent, t.AccentHover, t.AccentPressed = hum, s.RGBA(255, 207, 128, 255), s.RGBA(232, 170, 70, 255)
	t.AccentText = ink
	return t
}

func (a *app) view() {
	t := theme()
	ui.Current().SetThemes(t, t)
	settings := ui.NewSignal(false)
	ui.Column().Style(root).Children(func() {
		ui.Row().Style(bar).Children(func() {
			ui.Text("Geoguesser").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(hum))
			ui.Text(a.feed.Get).Label("Feed").Style(body, s.Grow(1), s.SingleLine(true))
			ui.Text(func() string {
				if a.rounds.Get() == 0 {
					return ""
				}
				return fmt.Sprintf("%d points in %d", a.total.Get(), a.rounds.Get())
			}).Style(strong)

			ui.Dynamic(func() {
				mics := a.mics.Get()
				if len(mics) == 0 {
					ui.Text("No microphone").Style(body)
					return
				}
				var ids []string
				for _, m := range mics {
					ids = append(ids, m.ID)
				}
				ui.SelectNamed(a.mic, ids, func(id string) string {
					for _, m := range mics {
						if m.ID == id {
							return m.Name
						}
					}
					return ""
				}).Label("Microphone").Style(s.Width(164)).Disabled(func() bool { return a.phase.Get() == recording })
			})
			ui.Button(func() string {
				if a.phase.Get() == recording {
					return "Stop recording"
				}
				return "Record here"
			}).Disabled(func() bool { return !a.ready.Get() || a.phase.Get() == preparing }).OnClick(func() {
				if a.phase.Peek() == recording {
					a.stopRecording()
				} else {
					a.record()
				}
			})
			ui.PrimaryButton(func() string {
				if a.phase.Get() == preparing {
					return "Cancel"
				}
				return "Open recording"
			}).Disabled(func() bool { return !a.ready.Get() || a.phase.Get() == recording }).OnClick(func() {
				if a.phase.Peek() == preparing {
					a.clear()
					a.phase.Set(idle)
				} else {
					a.pick()
				}
			})
			ui.Button("New round").Disabled(func() bool {
				p := a.phase.Get()
				return !a.ready.Get() || p == preparing || p == recording
			}).OnClick(a.newRound)
			ui.Button("Settings").OnClick(func() { settings.Set(true) })
		})
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			a.mapView()
			ui.Column().Style(side).Children(a.sidebar)
		})
		ui.Show(func() bool { p := a.phase.Get(); return p == guessing || p == revealed }, a.spectrogramView)
	}).OnFileDrop(func(names []string) {
		if p := a.phase.Peek(); len(names) > 0 && a.ready.Peek() && p != recording && p != preparing {
			go a.load(names[0])
		}
	})
	a.settings(settings)
	asking := ui.NewSignal(false)
	ui.Effect(func() { asking.Set(a.opened.Get() != "") })
	ui.Effect(func() {
		if !asking.Get() { // closed with Escape too
			a.opened.Set("")
		}
	})
	ui.Dialog(asking, func(panel ui.Element) {
		panel.Style(s.Width(430), s.Gap(14))
		a.askWhen()
	})
}

// askWhen asks when the opened recording was made.
func (a *app) askWhen() {
	ui.Text("Recording start · local time").Style(heading)
	about := a.opened.Peek() + ", " + clock(a.clip.Duration()) + " long."
	if a.from != "" {
		about += " The time below is from " + a.from + ". Correct it if you know better."
	}
	ui.Text(about).Style(body)
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.DateInput(a.when).Label("Date")
		ui.TimeInput(a.when).Label("Time it began")
		ui.NumberInput(a.seconds, 0, 59.999, 0.001).Label("Seconds").Style(s.Width(130))
		ui.Text("s").Style(body)
	})
	if whole := a.clip.Duration(); whole > maxRecord.Seconds() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text("Listen to").Style(strong, s.Shrink(0))
			ui.Select(a.hour, []string{clearestHour, chosenHour}).Label("Listen to").Style(s.Width(270))
		})
		ui.Show(func() bool { return a.hour.Get() == chosenHour }, func() {
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Text("From minute").Style(strong)
				ui.NumberInput(a.begin, 0, math.Floor((whole-minRecord.Seconds())/60), 1).Label("Listen from minute").Style(s.Width(120))
			})
		})
		ui.Text("Only an hour is searched for the place. The time above is still when the whole file began.").Style(body)
	}
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text("Time known").Style(strong)
		ways := timeChoices()
		ui.Select(a.how, ways).Label("How sure").Style(s.Width(150))
	})
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text("Search").Style(strong)
		ui.Select(a.where, []string{nearHere, anywhere}).Label("Where to look").Style(s.Width(280))
	})
	ui.Text(func() string {
		at := withSeconds(a.when.Get(), a.seconds.Get())
		if a.how.Get() == toTheDay {
			return "Search 12 hours either side of local noon."
		}
		return at.Format("MST (UTC-07:00)") + "   /   " + at.UTC().Format("02 Jan 2006 · 15:04:05.000 UTC")
	}).Label("Time zone").Style(strong, s.TextColor(robot))
	ui.Text("A wider time range takes longer to search. With one flight, a clock error can move the result along the flight path.").Style(body)
	tooWide := func() bool { return a.where.Get() == anywhere && a.how.Get() == toTheDay }
	ui.Text(func() string {
		if tooWide() {
			return "To look worldwide, the time has to be known to half an hour."
		}
		if a.where.Get() == anywhere {
			return "Worldwide only works for yesterday and before."
		}
		if a.how.Get() == toTheDay {
			return "For recordings from before the last six hours, about 1 GB of flight positions is downloaded, as all of the day has to be looked at."
		}
		return "For recordings from before the last six hours, a few hundred MB of flights are downloaded. Aircraft that cannot be the ones heard are ruled out first."
	}).Style(body)
	ui.Row().Style(s.Gap(10), s.Justify(s.End)).Children(func() {
		ui.Button("Cancel").OnClick(func() { a.opened.Set("") })
		ui.PrimaryButton("Find where").Disabled(tooWide).OnClick(a.search)
	})
}

func (a *app) sidebar() {
	// Several places can take more room than there is.
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(14)).Children(func() {
		ui.Dynamic(func() {
			a.redraw.Get()
			switch a.phase.Get() {
			case idle:
				ui.Text("Locate a recording").Style(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(paper))
				ui.Text("Drop audio or video here, or open a file. Set the start time and search area to compare its pitch changes with aircraft tracks.").Style(body)
				ui.Text("Live microphone").Style(heading)
				ui.Text("Choose a microphone above and select Record here. A quiet window and several passing aircraft work best.").Style(body)
				ui.Text("Practice").Style(heading)
				ui.Text("Find a hidden location around New York using recent flights and simulated audio.").Style(body)
				ui.Segmented(a.level, "Easy", "Normal", "Hard").Label("Noise level")
				ui.Text("Map key").Style(heading)
				ui.Text("▲   Propeller aircraft").Style(strong, s.TextColor(hum))
				ui.Text("●   Your pin").Style(strong, s.TextColor(you))
				ui.Text("●   Solver location").Style(strong, s.TextColor(robot))
			case preparing:
				ui.Text("Preparing the recording").Style(heading)
			case recording:
				ui.Text("Listening").Style(heading)
				ui.Text("It works indoors too: put the microphone by a window and keep the room quiet. The longer it runs, up to an hour, the more aircraft pass and the surer the answer. Two propeller aircraft are usually enough, and you need not hear them yourself. Stop when you like, and the app looks for this spot from the sound.").Style(body)
			case guessing:
				a.guessPanel()
			case revealed:
				a.resultPanel()
			}
		})
		ui.Text(a.message.Get).Label("Message").Style(strong)
	})
	ui.Text(a.air.Get).Style(body)
	ui.Show(func() bool { p := a.phase.Get(); return p == guessing || p == revealed }, func() {
		ui.Text(func() string {
			switch v := a.solving.Get(); {
			case v < 1:
				return fmt.Sprintf("Solver: %d%%", int(v*100))
			case a.failure != nil:
				return "Solver: " + a.failure.Error()
			}
			return fmt.Sprintf("Solver: done in %.1f s", a.answer.Took.Seconds())
		}).Label("Solver").Style(s.FontSize(13), s.TextColor(robot))
		ui.ProgressBar(a.solving).Style(s.Width(s.Fill))
	})
}

func (a *app) guessPanel() {
	at := time.UnixMilli(int64(math.Round(a.round.Clip.Start * 1000)))
	ui.Text("Recorded at " + at.Format("15:04:05.999 MST")).Style(heading)
	if a.file != "" {
		ui.Text(a.file + ", " + at.Format("Monday 2 January 2006")).Style(strong)
		ui.Text(func() string {
			if a.solving.Get() < 1 {
				return "The solver is looking for where this was. If you know, mark it to see how close it comes."
			}
			return "If you know where this was, mark it to see how close the solver came."
		}).Style(body)
	} else if a.round.Known {
		ui.Text("1. Find a falling line in the recording below, and drag there.\n2. Choose a propeller aircraft (amber) that was passing something at that moment.\n3. Click the map to place your pin. The curve that aircraft makes there is drawn over the recording: move the pin until they agree.").Style(body)
	} else {
		ui.Text(func() string {
			if a.solving.Get() < 1 {
				return "The solver is looking for you. Mark where you really are to see how close it comes."
			}
			return "Mark where you really are to see how close the solver came."
		}).Style(body)
	}
	ui.Dynamic(func() {
		if p, ok := a.plane(a.picked.Get()); ok {
			kind := p.track.Meta.Type
			if kind == "" {
				kind = "type not reported"
			}
			ui.Text(p.track.Name()+", "+kind+", "+p.kind.String()).Style(strong, s.TextColor(hum))
			if f, ok := a.fit(a.pin.Get(), p.track.Hex); ok {
				near, when := math.Inf(1), 0
				for i, h := range f.heard {
					if h.OK && h.Distance < near {
						near, when = h.Distance, i
					}
				}
				ui.Text(fmt.Sprintf("From your pin: nearest at %s, %s away. Match %.1f, %s.",
					clock(float64(when)*sound.FrameHop), distance(near), f.score, verdict(f.score))).Label("Match").Style(body)
			}
		}
	})
	ui.Dynamic(func() {
		if pin := a.pin.Get(); pin != (geo.LatLon{}) {
			a.coordinates("Your pin", pin)
		}
	})
	text := "Guess here"
	if a.file != "" {
		text = "It was here"
	} else if !a.round.Known {
		text = "I am here"
	}
	ui.PrimaryButton(text).Style(s.Width(s.Fill)).
		Disabled(func() bool { return a.pin.Get() == geo.LatLon{} }).OnClick(a.guess)
	if !a.round.Known && a.solving.Get() == 1 {
		if a.failure == nil {
			a.solverResult(false)
		} else {
			a.advice()
		}
	}
}

// passedList tells what there was to hear where the player was, so that a miss
// can be told from a sky without aircraft.
func (a *app) passedList() {
	if len(a.passed) == 0 {
		ui.Text(fmt.Sprintf("No aircraft came within %s of you while recording.", distance(passes))).Style(body)
		return
	}
	ui.Text("What passed you").Style(heading)
	for _, p := range a.passed {
		kind := p.kind
		if kind == "" {
			kind = p.sort.String()
		} else {
			kind += ", " + p.sort.String()
		}
		ui.ButtonBase().Label("Show " + p.name).Style(s.Width(s.Fill)).OnClick(func() { a.picked.Set(p.hex) }).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				ui.Text(p.name + ", " + kind).Style(strong)
				ui.Text(fmt.Sprintf("%s away at %s: %s", distance(p.near), clock(p.when), verdict(p.score))).Style(s.FontSize(12), s.TextColor(faint))
			})
		})
	}
}

func verdict(score float64) string {
	switch {
	case score < 6:
		return "not heard"
	case score < 14:
		return "heard faintly"
	}
	return "heard clearly"
}

// written is a place as maps take it, to about a metre.
func written(p geo.LatLon) string { return fmt.Sprintf("%.5f, %.5f", p.Lat, p.Lon) }

// coordinates shows where a place is, to be copied.
func (a *app) coordinates(name string, p geo.LatLon) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Gap(1)).Children(func() {
			ui.Text(name).Style(s.FontSize(12), s.TextColor(faint))
			ui.Text(written(p)).Style(strong)
		})
		a.copyButton(name, p)
	})
}

func (a *app) copyButton(name string, p geo.LatLon) {
	ui.Button(func() string {
		if a.copied.Get() == p {
			return "Copied"
		}
		return "Copy"
	}).Label("Copy " + name).Style(s.NoShrink(true)).OnClick(func() {
		a.copy(written(p))
		a.copied.Set(p)
	})
}

func (a *app) resultPanel() {
	if a.round.Known {
		d := geo.Distance(a.pin.Peek(), a.round.Spot)
		ui.Text(distance(d)+" off").Style(s.FontSize(26), s.FontWeight(s.Bold), s.TextColor(you))
		ui.Text(fmt.Sprintf("%d of 5000 points", game.Points(d))).Style(strong)
		a.coordinates("The hidden spot", a.round.Spot)
	}
	if a.solving.Get() < 1 {
		ui.Text("You were faster than the solver.").Style(body)
		return
	}
	if a.failure == nil {
		a.solverResult(true)
	} else {
		ui.Text("The solver could not place it.").Style(strong)
	}
	if !a.round.Known {
		a.passedList()
	}
}

func (a *app) solverResult(known bool) {
	if known {
		ui.Text("Solver: "+distance(geo.Distance(a.answer.Spot, a.round.Spot))+" off").
			Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(robot))
	}
	if len(a.answer.Rivals()) == 0 { // they are listed with theirs below
		a.coordinates("The solver's place", a.answer.Spot)
	}
	ui.Text("It recognized " + strings.Join(aircraft(a.answer.Guess), ", ") + ". Their curves are drawn in blue over the recording.").Style(body)
	if a.round.Slack > 0 {
		off := "at the time you gave"
		if ms := int(math.Round(math.Abs(a.answer.Clock) * 1000)); ms > 0 {
			offset := clock(float64(ms / 1000))
			if ms%1000 != 0 {
				offset += strings.TrimRight(fmt.Sprintf(".%03d", ms%1000), "0")
			}
			off = offset + map[bool]string{true: " later", false: " earlier"}[a.answer.Clock > 0] + " than you gave"
		}
		ui.Text("It began at " + time.UnixMilli(int64(math.Round(a.round.Clip.Start*1000))).Format("15:04:05.999 MST") + ", " + off + ".").Label("Clock").Style(strong)
	}
	switch {
	case a.answer.Doubtful():
		ui.Text("This is only a guess: chance alone fits about as well.").Style(strong, s.TextColor(you))
		a.advice()
	case a.answer.Clear < solver.Weak:
		ui.Text("This is a weak match, and may well be wrong.").Style(strong)
	}
	if a.answer.ByStatedTime() {
		text := "Only one aircraft was made out, so the place is only as good as the time you gave."
		if p, ok := a.plane(a.answer.Matches[0].Hex); ok {
			mid := a.round.Clip.Start + a.round.Clip.Duration()/2
			from, _, ok := p.at(mid - 5)
			to, _, ok2 := p.at(mid + 5)
			if ok && ok2 {
				text += " Every 10 seconds that is off move it by " + distance(geo.Distance(from, to)) + "."
			}
		}
		ui.Text(text).Label("Only one aircraft").Style(strong)
	}
	if rivals := a.answer.Rivals(); len(rivals) > 0 {
		ui.Text(fmt.Sprintf("It could be any of these %d places", len(rivals)+1)).Style(heading)
		if a.answer.Slack > solver.Sure {
			// Of so many times and places, some fit by chance.
			ui.Text("None of them stands out, so it may be somewhere else altogether. A longer recording or a surer time helps.").Style(body)
		}
		for i, g := range append([]solver.Guess{a.answer.Guess}, rivals...) {
			about := strings.Join(aircraft(g), ", ") + " at " + written(g.Spot)
			if g.Interpolated {
				about += " (estimated flight path across a gap in tracking)"
			}
			if g.Clock != a.answer.Clock {
				about += fmt.Sprintf(" (start %+.1f s from stated time)", g.Clock)
			}
			if i > 0 {
				about += ", " + distance(geo.Distance(g.Spot, a.answer.Spot)) + " from 1"
			}
			fits := "Fits best"
			if i > 0 {
				fits = fmt.Sprintf("Fits %.0f%% as well", 100*g.Score/a.answer.Score)
			}
			if known {
				fits += ", " + distance(geo.Distance(g.Spot, a.round.Spot)) + " off"
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.ButtonBase().Label(fmt.Sprintf("Show place %d", i+1)).Style(s.Grow(1), s.MinWidth(0)).OnClick(func() { a.camera.Set(camera{g.Spot, 12}) }).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
						ui.Text(fmt.Sprintf("%d. %s", i+1, fits)).Style(strong)
						ui.Text(about).Style(s.FontSize(12), s.TextColor(faint))
					})
				})
				a.copyButton(fmt.Sprintf("place %d", i+1), g.Spot)
			})
		}
	}
}

// advice tells what may help where little or nothing was found.
func (a *app) advice() {
	if a.file == "" {
		ui.Text("A longer recording, or a quieter place, gives more to go by.").Style(body)
		return
	}
	text := "Check the date and time first: they matter most. "
	if a.round.World {
		text += "Worldwide, at least two aircraft have to be heard. If you know it is around New York, look there only."
	} else {
		text += "If it was not around New York and New Jersey, look anywhere in the world. Wind, waves and voices can drown a hum, and some aircraft do not report where they are."
	}
	ui.Text(text).Label("Advice").Style(body)
}

// aircraft names those that a place rests on. One lost for a while is matched in
// parts.
func aircraft(g solver.Guess) (names []string) {
	for _, m := range g.Matches {
		if !slices.Contains(names, m.Name) {
			names = append(names, m.Name)
		}
	}
	return names
}

func (a *app) plane(hex uint32) (plane, bool) {
	for _, p := range a.planes {
		if p.track.Hex == hex && hex != 0 {
			return p, true
		}
	}
	return plane{}, false
}

func clock(sec float64) string { return fmt.Sprintf("%d:%02d", int(sec)/60, int(sec)%60) }

func distance(m float64) string {
	if m < 1000 {
		return fmt.Sprintf("%.0f m", m)
	}
	return fmt.Sprintf("%.1f km", m/1000)
}

func write(p *ui.Painter, text string, size, x, y float32, c s.Color) float32 {
	l := p.ShapeText(text, s.FontSize(size), 0)
	p.Text(l, x, y, c)
	return l.Width
}

// repaints paints a drawing again when anything it may show changes: painting
// itself does not follow signals.
func (a *app) repaints(el *ui.Element) {
	ui.Effect(func() {
		a.redraw.Get()
		a.phase.Get()
		a.camera.Get()
		a.pin.Get()
		a.picked.Get()
		a.cursor.Get()
		el.Repaint()
	})
}

const gutter = 46 // of the spectrogram, for its frequencies

func (a *app) spectrogramView() {
	var box ui.Element
	drag := func(x float32) {
		if a.round != nil {
			w := box.Bounds().W - gutter
			a.scrub(float64((x-gutter)/w) * a.round.Clip.Duration())
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(panel), s.Padding(10, 14, 12, 14), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Button(func() string {
				if a.playing.Get() {
					return "Pause"
				}
				return "Play"
			}).Disabled(func() bool { a.redraw.Get(); return a.round == nil }).OnClick(a.togglePlay)
			ui.Text(func() string {
				a.redraw.Get()
				if a.round == nil {
					return ""
				}
				return clock(a.cursor.Get()) + " of " + clock(a.round.Clip.Duration())
			}).Style(strong)
			ui.Text("Drag across the spectrum to seek").Style(body, s.Grow(1))
			ui.Button("Fit map").OnClick(a.fitMap)
			for _, z := range []struct {
				name string
				step float64
			}{{"Zoom out", -1}, {"Zoom in", 1}} {
				ui.Button(z.name).OnClick(func() {
					c := a.camera.Peek()
					c.zoom = min(17, max(3, c.zoom+z.step))
					a.camera.Set(c)
				})
			}
		})
		ui.Box().Ref(&box).Label("Recording").Style(s.Width(s.Fill), s.Height(210), s.Cursor(s.CursorPointer)).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress || ev.Kind == ui.PointerMove {
					drag(ev.X)
				}
			}).Draw(a.drawSpectrogram)
		a.repaints(&box)
	})
}

func (a *app) drawSpectrogram(p *ui.Painter, r ui.Rect) {
	at := ui.Rect{X: r.X + gutter, Y: r.Y, W: r.W - gutter, H: r.H}
	p.Fill(at, s.RGBA(12, 16, 24, 255), 0)
	y := func(hz float64) float32 {
		return at.Y + at.H*float32((highShown-hz)/(highShown-lowShown))
	}
	for hz := 100.0; hz < highShown; hz += 100 {
		write(p, fmt.Sprintf("%.0f Hz", hz), 11, r.X, y(hz)-8, faint)
	}
	if a.round == nil {
		return
	}
	w, h := a.picture.Size()
	p.ImageRegion(a.picture, ui.Rect{W: float32(w), H: float32(h)}, at)
	dur := a.round.Clip.Duration()
	x := func(t float64) float32 { return at.X + at.W*float32(t/dur) }
	p.Clip(at, 0, func() {
		// Beside the lines, not over them, so that both can be seen.
		curve := func(f fit, name string, col s.Color) {
			most := float64(a.prefs.Harmonics + 1)
			if f.tone {
				most = 1
			}
			near, when := math.Inf(1), 0
			for i, v := range f.heard {
				if v.OK && v.Distance < near {
					near, when = v.Distance, i
				}
			}
			at := func(i int, k float64) (float32, float32) {
				return x(a.hum.Start - a.round.Clip.Start + float64(i)*sound.FrameHop), y(f.pitch * f.heard[i].Shift * k)
			}
			for k := 1.0; k <= most; k++ {
				var pts [][2]float32
				flush := func() {
					if len(pts) > 1 {
						p.StrokePolyline(pts, 1.5, col)
					}
					pts = nil
				}
				for i, v := range f.heard {
					// Far off, there is nothing to hear.
					if !v.OK || name != "" && v.Distance > max(3*near, 5000) {
						flush()
						continue
					}
					px, py := at(i, k)
					pts = append(pts, [2]float32{px, py})
				}
				flush()
			}
			if name != "" {
				px, py := at(when, most)
				label(p, name, px+6, max(r.Y+2, py-20), col)
			}
		}
		if a.phase.Peek() == revealed || !a.round.Known {
			for _, h := range a.heard {
				curve(h.fit, h.name, robot)
			}
		}
		if f, ok := a.fit(a.pin.Peek(), a.picked.Peek()); ok {
			curve(f, "", you)
		}
		c := x(a.cursor.Peek())
		p.Line(c, at.Y, c, at.Y+at.H, 1, paper)
	})
}

// camera is what the map shows: its middle and its zoom, as web maps count it.
type camera struct {
	at   geo.LatLon
	zoom float64
}

var home = camera{geo.LatLon{Lat: 40.55, Lon: -73.95}, 8.3}

// frame shows both spots.
func frame(a, b geo.LatLon) camera {
	d := max(geo.Distance(a, b), 300)
	return camera{geo.LatLon{Lat: (a.Lat + b.Lat) / 2, Lon: (a.Lon + b.Lon) / 2}, min(15, max(8, 23.4-math.Log2(d)))}
}

// frameAll shows all of the spots.
func frameAll(spots []geo.LatLon) camera {
	lo, hi := spots[0], spots[0]
	for _, p := range spots {
		lo = geo.LatLon{Lat: min(lo.Lat, p.Lat), Lon: min(lo.Lon, p.Lon)}
		hi = geo.LatLon{Lat: max(hi.Lat, p.Lat), Lon: max(hi.Lon, p.Lon)}
	}
	c := frame(lo, hi)
	c.zoom = min(12, max(3, 23.4-math.Log2(max(geo.Distance(lo, hi), 300))))
	return c
}

func (c camera) scale() float64 { return 256 * math.Exp2(c.zoom) }

func (c camera) toScreen(p geo.LatLon, r ui.Rect) (x, y float32) {
	cx, cy := geo.Mercator(c.at)
	px, py := geo.Mercator(p)
	return r.X + r.W/2 + float32((px-cx)*c.scale()), r.Y + r.H/2 + float32((py-cy)*c.scale())
}

// fromScreen takes a point relative to the map's corner.
func (c camera) fromScreen(x, y float32, r ui.Rect) geo.LatLon {
	cx, cy := geo.Mercator(c.at)
	return geo.Unmercator(cx+float64(x-r.W/2)/c.scale(), cy+float64(y-r.H/2)/c.scale())
}

func (c camera) zoomed(by float64, x, y float32, r ui.Rect) camera {
	under := c.fromScreen(x, y, r)
	c.zoom = min(17, max(3, c.zoom+by))
	// Keep what is under the pointer there.
	ux, uy := geo.Mercator(under)
	c.at = geo.Unmercator(ux-float64(x-r.W/2)/c.scale(), uy-float64(y-r.H/2)/c.scale())
	return c
}

// Never expose the hidden spot or solver guesses during a practice round.
func (a *app) fitMap() {
	var spots []geo.LatLon
	if pin := a.pin.Peek(); pin != (geo.LatLon{}) {
		spots = append(spots, pin)
	}
	if a.round != nil && (a.phase.Peek() == revealed || !a.round.Known) {
		if a.round.Known {
			spots = append(spots, a.round.Spot)
		}
		if a.solving.Peek() == 1 && a.failure == nil && len(a.answer.Matches) > 0 {
			spots = append(spots, a.answer.Spot)
			for _, g := range a.answer.Rivals() {
				spots = append(spots, g.Spot)
			}
		}
	}
	if len(spots) == 0 {
		a.camera.Set(home)
		return
	}
	a.camera.Set(frameAll(spots))
}

func (a *app) mapView() {
	var box ui.Element
	var fromX, fromY float32
	var from camera
	var down, dragged bool
	ui.Box().Ref(&box).Label("Map").Style(s.Grow(1), s.Basis(0), s.Height(s.Fill)).
		OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				fromX, fromY, from, down, dragged = ev.X, ev.Y, a.camera.Peek(), ev.Button == 0, false
			case ui.PointerMove:
				if !down {
					return
				}
				dx, dy := ev.X-fromX, ev.Y-fromY
				if dragged = dragged || dx*dx+dy*dy > 16; dragged {
					cx, cy := geo.Mercator(from.at)
					a.camera.Set(camera{geo.Unmercator(cx-float64(dx)/from.scale(), cy-float64(dy)/from.scale()), from.zoom})
				}
			case ui.PointerRelease:
				if down && !dragged {
					a.clickMap(ev.X, ev.Y, box.Bounds())
				}
				down = false
			case ui.PointerCancel:
				down = false
			}
		}).
		OnScroll(func(ev ui.ScrollEvent) bool {
			_, dy := ev.Distance()
			a.camera.Set(a.camera.Peek().zoomed(-float64(dy)/160, ev.X, ev.Y, box.Bounds()))
			return true
		}).
		Draw(a.drawMap)
	a.repaints(&box)
}

// clickMap chooses the aircraft under the pointer, or else places the pin.
func (a *app) clickMap(x, y float32, r ui.Rect) {
	if a.phase.Peek() != guessing {
		return
	}
	r.X, r.Y = 0, 0
	c := a.camera.Peek()
	best, hex := float32(14), uint32(0)
	for _, p := range a.planes {
		if at, _, ok := p.at(a.now()); ok && (p.kind != flights.Jet || a.prefs.Traffic == 0) {
			px, py := c.toScreen(at, r)
			if d := float32(math.Hypot(float64(px-x), float64(py-y))); d < best {
				best, hex = d, p.track.Hex
			}
		}
	}
	if hex != 0 {
		a.picked.Set(hex)
		return
	}
	a.pin.Set(c.fromScreen(x, y, r))
}

// now is the moment of the recording the cursor is at.
func (a *app) now() float64 { return a.round.Clip.Start + a.cursor.Peek() }

// at is where the aircraft was, and its velocity.
func (p plane) at(t float64) (geo.LatLon, sound.Vec, bool) {
	for _, path := range p.paths {
		if t >= path.Start && t <= path.End() {
			pos, vel := path.At(t)
			return path.Frame.LatLon(pos.X, pos.Y), vel, true
		}
	}
	return geo.LatLon{}, sound.Vec{}, false
}

func (a *app) drawMap(p *ui.Painter, r ui.Rect) {
	c := a.camera.Peek()
	p.Clip(r, 0, func() {
		p.Fill(r, s.RGBA(30, 36, 46, 255), 0)
		a.drawTiles(p, r, c)
		if a.round != nil {
			a.drawPlanes(p, r, c)
			a.drawSpots(p, r, c)
		}
		const credit = "Map © OpenStreetMap contributors. Flights: adsb.fi. Weather: Open-Meteo"
		l := p.ShapeText(credit, s.FontSize(11), 0)
		p.Fill(ui.Rect{X: r.X + r.W - l.Width - 12, Y: r.Y + r.H - 20, W: l.Width + 12, H: 20}, shadow, 0)
		p.Text(l, r.X+r.W-l.Width-6, r.Y+r.H-17, paper)
	})
}

func (a *app) drawTiles(p *ui.Painter, r ui.Rect, c camera) {
	if a.tiles == nil {
		return
	}
	z := min(17, int(math.Round(c.zoom)))
	n := 1 << z
	size := c.scale() / float64(n)
	cx, cy := geo.Mercator(c.at)
	left, top := cx*float64(n)-float64(r.W)/2/size, cy*float64(n)-float64(r.H)/2/size
	for y := int(math.Floor(top)); float64(y) < top+float64(r.H)/size; y++ {
		for x := int(math.Floor(left)); float64(x) < left+float64(r.W)/size; x++ {
			if x < 0 || y < 0 || x >= n || y >= n {
				continue
			}
			dst := ui.Rect{X: r.X + float32((float64(x)-left)*size), Y: r.Y + float32((float64(y)-top)*size), W: float32(size) + 0.5, H: float32(size) + 0.5}
			// Until a tile is here, the part of a wider one that covers it.
			for up := 0; up <= 4; up++ {
				b := a.tiles.get(tileKey{z - up, x >> up, y >> up}, up == 0)
				if b == nil {
					continue
				}
				part := float32(256) / float32(int(1)<<up)
				mask := 1<<up - 1
				p.ImageRegion(b, ui.Rect{X: float32(x&mask) * part, Y: float32(y&mask) * part, W: part, H: part}, dst)
				break
			}
		}
	}
}

func (a *app) drawPlanes(p *ui.Painter, r ui.Rect, c camera) {
	now, picked := a.now(), a.picked.Peek()
	for _, pl := range a.planes {
		if a.prefs.Traffic == 1 && pl.kind == flights.Jet && pl.track.Hex != picked {
			continue
		}
		at, vel, ok := pl.at(now)
		if !ok {
			continue
		}
		col, size, trail := hum, float32(6), 40.0
		if pl.kind == flights.Jet {
			col, size, trail = faint, 4, 15
		}
		from, to := now-trail, now
		if pl.track.Hex == picked {
			from, to = a.round.Clip.Start, a.round.Clip.Start+a.round.Clip.Duration()
		}
		if a.prefs.Trails == 2 || a.prefs.Trails == 1 && pl.track.Hex != picked {
			from = to + 1
		}
		var pts [][2]float32
		for t := from; t <= to; t += 2 {
			if q, _, ok := pl.at(t); ok {
				x, y := c.toScreen(q, r)
				pts = append(pts, [2]float32{x, y})
			}
		}
		if len(pts) > 1 {
			p.StrokePolyline(pts, 1.5, col)
		}
		x, y := c.toScreen(at, r)
		if !(ui.Rect{X: r.X - 20, Y: r.Y - 20, W: r.W + 40, H: r.H + 40}).Contains(ui.Point{X: x, Y: y}) {
			continue
		}
		// An arrowhead along its course.
		n := float32(max(1, math.Hypot(vel.X, vel.Y)))
		dx, dy := float32(vel.X)/n*size, -float32(vel.Y)/n*size
		arrow := new(ui.Path).MoveTo(x+dx*1.5, y+dy*1.5).LineTo(x-dx-dy, y-dy+dx).LineTo(x-dx*0.4, y-dy*0.4).LineTo(x-dx+dy, y-dy-dx).Close()
		p.FillPath(arrow, col)
		if pl.track.Hex == picked {
			p.StrokePath(new(ui.Path).Circle(x, y, 13), 1.5, hum)
			label(p, pl.track.Name(), x+17, y-8, hum)
		} else if a.prefs.Labels == 1 || a.prefs.Labels == 0 && pl.kind != flights.Jet && c.zoom >= 9.5 {
			label(p, pl.track.Name(), x+10, y-8, paper)
		}
	}
}

func label(p *ui.Painter, text string, x, y float32, c s.Color) {
	l := p.ShapeText(text, s.FontSize(11), 0)
	p.Fill(ui.Rect{X: x - 3, Y: y - 1, W: l.Width + 6, H: l.Height + 2}, shadow, 3)
	p.Text(l, x, y, c)
}

func (a *app) drawSpots(p *ui.Painter, r ui.Rect, c camera) {
	mark := func(at geo.LatLon, col s.Color, name string, solid bool) (x, y float32) {
		x, y = c.toScreen(at, r)
		dot := new(ui.Path).Circle(x, y, 6)
		p.FillPath(new(ui.Path).Circle(x, y, 9), shadow)
		if solid {
			p.FillPath(dot, col)
		} else {
			p.StrokePath(dot, 2, col)
		}
		if name != "" {
			label(p, name, x+13, y-8, col)
		}
		return x, y
	}
	pin := a.pin.Peek()
	open := a.phase.Peek() == revealed
	if open || !a.round.Known {
		if a.solving.Peek() == 1 && a.failure == nil {
			name := "Solver"
			for i, g := range a.answer.Rivals() {
				name = "Solver 1"
				x, y := mark(g.Spot, robot, "", false)
				label(p, fmt.Sprintf("Solver %d", i+2), x+13, y+9, robot)
			}
			// Often under the true spot, so its name goes below that one's.
			x, y := mark(a.answer.Spot, robot, "", true)
			label(p, name, x+13, y+9, robot)
		}
	}
	if open && a.round.Known {
		x0, y0 := c.toScreen(pin, r)
		x1, y1 := c.toScreen(a.round.Spot, r)
		p.StrokePolyline([][2]float32{{x0, y0}, {x1, y1}}, 1.5, truth)
		mark(a.round.Spot, truth, "Recorded here", true)
	}
	if pin != (geo.LatLon{}) {
		mark(pin, you, "Your pin", true)
	}
}
