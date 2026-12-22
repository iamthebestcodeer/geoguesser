package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/audiocapture"
)

// pulse records through PulseAudio's or PipeWire's own tools. MyGo's Linux
// backend knows only the default microphone and a list of ALSA plugins.
type pulse struct{}

// newBackend returns nil, which is MyGo's own backend, where there is no pulse.
func newBackend() audiocapture.Backend {
	for _, tool := range []string{"pactl", "parec"} {
		if _, err := exec.LookPath(tool); err != nil {
			return nil
		}
	}
	if _, err := (pulse{}).Devices(); err != nil {
		return nil
	}
	return pulse{}
}

// Devices lists the microphones, the default one first. Sources that carry what
// the computer plays are left out: only live recordings are to be placed.
func (pulse) Devices() ([]audiocapture.Device, error) {
	out, err := exec.Command("pactl", "-f", "json", "list", "sources").Output()
	if err != nil {
		return nil, fmt.Errorf("listing microphones: %w", err)
	}
	def, _ := exec.Command("pactl", "get-default-source").Output()
	return parseSources(out, strings.TrimSpace(string(def)))
}

func parseSources(list []byte, def string) ([]audiocapture.Device, error) {
	var sources []struct {
		Name, Description string
		Mute              bool
		Monitor           string `json:"monitor_source"`
		Properties        map[string]any
	}
	if err := json.Unmarshal(list, &sources); err != nil {
		return nil, fmt.Errorf("listing microphones: %w", err)
	}
	var out []audiocapture.Device
	for _, s := range sources {
		if s.Monitor != "" || s.Properties["device.class"] == "monitor" || strings.HasSuffix(s.Name, ".monitor") {
			continue
		}
		d := audiocapture.Device{ID: s.Name, Name: s.Description, Kind: audiocapture.KindMicrophone, IsDefault: s.Name == def}
		if s.Mute {
			d.Name = "(muted) " + d.Name
		}
		if d.IsDefault {
			out = slices.Insert(out, 0, d)
		} else {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p pulse) Open(req audiocapture.StreamRequest) (audiocapture.Stream, error) {
	devices, err := p.Devices()
	if err != nil {
		return nil, err
	}
	if req.SystemAudio || !slices.ContainsFunc(devices, func(d audiocapture.Device) bool { return d.ID == req.DeviceID }) {
		return nil, audiocapture.ErrDeviceNotFound
	}
	cmd := exec.Command("parec", "--raw", "--format=float32le", "--latency-msec=50", "--client-name=Geoguesser",
		"--device="+req.DeviceID, fmt.Sprintf("--rate=%d", req.Format.SampleRate), fmt.Sprintf("--channels=%d", req.Format.Channels))
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &pulseStream{cmd: cmd, pipe: pipe, format: req.Format}, nil
}

type pulseStream struct {
	cmd    *exec.Cmd
	pipe   io.ReadCloser
	format audiocapture.Format
	buf    []byte
}

func (s *pulseStream) Format() audiocapture.Format { return s.format }

func (s *pulseStream) Read(dst []float32) (int, error) {
	dst = dst[:min(len(dst), s.format.SampleRate/50*s.format.Channels)]
	dst = dst[:len(dst)-len(dst)%s.format.Channels] // whole frames
	if cap(s.buf) < 4*len(dst) {
		s.buf = make([]byte, 4*len(dst))
	}
	b := s.buf[:4*len(dst)]
	n, err := io.ReadFull(s.pipe, b)
	n = n / 4 / s.format.Channels * s.format.Channels
	for i := range dst[:n] {
		dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = io.EOF
	}
	return n, err
}

func (s *pulseStream) Close() error {
	s.cmd.Process.Kill()
	s.cmd.Wait() // killed, so its error says nothing
	return nil
}
