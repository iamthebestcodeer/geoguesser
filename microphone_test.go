package main

import (
	"testing"

	"github.com/egoist/mygo/plugins/audiocapture"
)

const sources = `[
 {"name":"out.monitor","description":"Monitor of Headphones","mute":false,"monitor_source":"out","properties":{"device.class":"monitor"}},
 {"name":"usb","description":"USB Microphone","mute":false,"monitor_source":"","properties":{"device.class":"sound"}},
 {"name":"builtin","description":"Digital Microphone","mute":true,"monitor_source":"","properties":{"device.class":"sound"}}]`

func TestParseSources(t *testing.T) {
	got, err := parseSources([]byte(sources), "builtin")
	if err != nil {
		t.Fatal(err)
	}
	// The default comes first, and what the computer plays is no microphone.
	if len(got) != 2 || got[0].ID != "builtin" || !got[0].IsDefault || got[0].Name != "(muted) Digital Microphone" || got[1].ID != "usb" {
		t.Errorf("got %+v", got)
	}
}

func TestChooseMicrophone(t *testing.T) {
	a := newApp(traffic(t))
	tt := start(t, a)
	if !tt.HasText("No microphone") {
		t.Errorf("texts %q", tt.Texts())
	}
	found, _ := parseSources([]byte(sources), "builtin")
	a.setMicrophones(found)
	tt.Frame()
	if a.mic.Peek() != "builtin" || !tt.HasText("(muted) Digital Microphone") {
		t.Errorf("chose %q, texts %q", a.mic.Peek(), tt.Texts())
	}
	if err := tt.Click("Microphone"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	shoot(t, tt, "4-microphones")
	if err := tt.Click("USB Microphone"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mic.Peek() != "usb" {
		t.Errorf("chose %q", a.mic.Peek())
	}
	a.setMicrophones(found[:1]) // unplugged
	if a.mic.Peek() != "builtin" {
		t.Errorf("kept %q", a.mic.Peek())
	}
	a.setMicrophones(nil)
	tt.Frame()
	if !tt.HasText("No microphone") {
		t.Errorf("texts %q", tt.Texts())
	}
}

// Only where there is one: opens the default microphone for a moment and
// keeps nothing.
func TestPulse(t *testing.T) {
	b := newBackend()
	if b == nil {
		t.Skip("no PulseAudio")
	}
	devices, err := b.Devices()
	if err != nil || len(devices) == 0 {
		t.Skip("no microphone")
	}
	if _, err := b.Open(audiocapture.StreamRequest{DeviceID: "nonsense", Format: audiocapture.PresetSpeech}); err == nil {
		t.Error("opened an unknown microphone")
	}
	s, err := b.Open(audiocapture.StreamRequest{DeviceID: devices[0].ID, Format: audiocapture.PresetSpeech})
	if err != nil {
		t.Fatal(err)
	}
	buf, total := make([]float32, 4096), 0
	for total < 16000/4 {
		n, err := s.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		total += n
	}
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if n, err := s.Read(buf); err == nil {
		t.Errorf("read %d after closing", n)
	}
}
