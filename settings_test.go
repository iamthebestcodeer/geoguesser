package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPreferences(t *testing.T) {
	a := newApp(nil)
	a.dir = t.TempDir()
	p := defaults()
	p.Timing = "to 5 seconds"
	p.Region = anywhere
	p.Workers = 1
	p.Labels = 2
	if err := a.savePrefs(p); err != nil {
		t.Fatal(err)
	}
	if readPrefs(a.dir) != p || a.where.Peek() != anywhere || a.how.Peek() != p.Timing {
		t.Fatal("settings did not round trip")
	}
	bad := p
	bad.Timing = toTheDay
	if a.savePrefs(bad) == nil || readPrefs(a.dir) != p {
		t.Fatal("accepted incompatible settings")
	}
	if err := os.WriteFile(filepath.Join(a.dir, "preferences.json"), []byte(`{"Workers":-1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if readPrefs(a.dir) != defaults() {
		t.Fatal("invalid worker limit")
	}
}

func TestSettingsDialog(t *testing.T) {
	a := newApp(nil)
	a.dir = t.TempDir()
	tt := ui.NewTester(func() { a.ui = ui.Current(); a.view() }, 960, 640)
	defer tt.Close()
	tt.Frame()
	for _, name := range []string{"Settings", "Map & sound", "Hide jets", "Performance", "Single worker", "Save settings"} {
		if err := tt.Click(name); err != nil {
			t.Fatalf("%s: %v %q", name, err, tt.Texts())
		}
		tt.Frame()
	}
	if a.prefs.Traffic != 1 || a.prefs.Workers != 2 {
		t.Fatalf("%+v", a.prefs)
	}
}
