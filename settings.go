package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"geoguesser/internal/sound"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Preferences are desktop defaults. File names, coordinates and times
// never enter the settings file.
type preferences struct {
	Timing, Region                                     string
	Noise, Traffic, Labels, Trails, Harmonics, Workers int
}

func defaults() preferences {
	return preferences{Timing: "to 2 minutes", Region: nearHere, Harmonics: 2}
}

func timeChoices() []string {
	var names []string
	for _, w := range sureness {
		names = append(names, w.name)
	}
	return names
}

func (p preferences) valid() bool {
	return slices.Contains(timeChoices(), p.Timing) && (p.Region == nearHere || p.Region == anywhere && p.Timing != toTheDay) &&
		p.Noise >= 0 && p.Noise < 3 && p.Traffic >= 0 && p.Traffic < 2 && p.Labels >= 0 && p.Labels < 3 && p.Trails >= 0 && p.Trails < 3 && p.Harmonics >= 0 && p.Harmonics < 3 && p.Workers >= 0 && p.Workers < 3
}

func readPrefs(dir string) preferences {
	p := defaults()
	data, err := os.ReadFile(filepath.Join(dir, "preferences.json"))
	if err != nil || json.Unmarshal(data, &p) != nil || !p.valid() {
		return defaults()
	}
	return p
}

func (a *app) applyPrefs(p preferences) {
	a.prefs = p
	a.level.Set(p.Noise)
	a.where.Set(p.Region)
	a.how.Set(p.Timing)
	a.changed()
}

func (a *app) savePrefs(p preferences) error {
	if !p.valid() {
		return fmt.Errorf("Worldwide searches need a time known to half an hour or better.")
	}
	if a.dir != "" {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return err
		}
		f, err := os.CreateTemp(a.dir, "preferences-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if err = os.Rename(f.Name(), filepath.Join(a.dir, "preferences.json")); err != nil {
			return err
		}
	}
	a.applyPrefs(p)
	return nil
}

func (a *app) settings(open *ui.Signal[bool]) {
	ui.Dialog(open, func(panel ui.Element) {
		panel.Style(s.Width(520), s.Gap(12))
		ui.Text("Preferences").Style(s.FontSize(21), s.FontWeight(s.Bold))
		page := ui.NewSignal(0)
		ui.Segmented(page, "Search", "Map & sound", "Performance").Label("Settings page")
		p := a.prefs
		timing, region := ui.NewSignal(p.Timing), ui.NewSignal(p.Region)
		noise, traffic, labels, trails, harmonics, workers := ui.NewSignal(p.Noise), ui.NewSignal(p.Traffic), ui.NewSignal(p.Labels), ui.NewSignal(p.Trails), ui.NewSignal(p.Harmonics), ui.NewSignal(p.Workers)
		msg := ui.NewSignal("")
		choice := func(name string, value *ui.Signal[int], options ...string) {
			ui.Text(name).Style(strong)
			ui.Segmented(value, options...).Label(name)
		}
		ui.Dynamic(func() {
			switch page.Get() {
			case 0:
				ui.Text("Default search area").Style(strong)
				ui.Select(region, []string{nearHere, anywhere}).Label("Default search area").Style(s.Width(s.Fill))
				ui.Text("Recording time uncertainty").Style(strong)
				ui.Select(timing, timeChoices()).Label("Default time uncertainty").Style(s.Width(s.Fill))
				ui.Text("Choose the smallest range that includes the true start. A wrong timestamp can shift the result along the flight path.").Style(body)
				choice("Practice noise", noise, "Easy", "Normal", "Hard")
			case 1:
				choice("Aircraft on map", traffic, "All aircraft", "Hide jets")
				choice("Call signs", labels, "Automatic", "Always", "Selected")
				choice("Flight paths", trails, "Recent", "Selected", "Off")
				choice("Pitch curves", harmonics, "Fundamental", "Two", "Three")
			case 2:
				choice("CPU usage", workers, "Automatic", "Up to 4", "Single worker")
				ui.Text(fmt.Sprintf("Running with %d workers. Changes take effect on the next launch. The environment limit still applies.", sound.Workers())).Style(body)
				ui.Text("Lower limits leave more CPU time for other apps. They keep the same search area, flight candidates and pitch resolution.").Style(body)
			}
		})
		ui.Text(msg.Get).Style(body, s.TextColor(you))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Button("Restore defaults").OnClick(func() {
				d := defaults()
				timing.Set(d.Timing)
				region.Set(d.Region)
				noise.Set(d.Noise)
				traffic.Set(d.Traffic)
				labels.Set(d.Labels)
				trails.Set(d.Trails)
				harmonics.Set(d.Harmonics)
				workers.Set(d.Workers)
				msg.Set("")
			})
			ui.Box().Style(s.Grow(1))
			ui.Button("Cancel").OnClick(func() { open.Set(false) })
			ui.PrimaryButton("Save settings").OnClick(func() {
				p := preferences{timing.Peek(), region.Peek(), noise.Peek(), traffic.Peek(), labels.Peek(), trails.Peek(), harmonics.Peek(), workers.Peek()}
				if err := a.savePrefs(p); err != nil {
					msg.Set(err.Error())
					return
				}
				open.Set(false)
			})
		})
	})
}
