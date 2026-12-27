package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"

	"geoguesser/internal/flights"
	"geoguesser/internal/game"
	"geoguesser/internal/solver"
	"geoguesser/internal/sound"
	"geoguesser/internal/weather"
)

// openRate is what opened files are reduced to: all that aircraft are looked for
// by lies far below.
const openRate = 8000

// maxOpen is how much of a file is read. Of that, maxRecord is searched.
const maxOpen = 4 * time.Hour

// openAudio reads a sound or video file, up to maxOpen.
// FFmpeg reads the most kinds; without it, what MyGo can.
func openAudio(ctx context.Context, name string) (sound.Clip, error) {
	c := sound.Clip{Rate: openRate}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		if c, err = decode(name); err != nil {
			return c, fmt.Errorf("%w; installing ffmpeg lets more kinds be opened", err)
		}
	} else {
		cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error", "-i", "file:"+name, "-map", "0:a:0", "-ac", "1",
			"-ar", strconv.Itoa(openRate), "-t", strconv.Itoa(int(maxOpen.Seconds())), "-f", "f32le", "-")
		var out, trouble bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &trouble
		if err := cmd.Run(); err != nil && out.Len() == 0 {
			if ctx.Err() != nil {
				return c, ctx.Err()
			}
			return c, errors.New("there is no sound in it that can be read")
		}
		raw := out.Bytes()
		c.Samples = make([]float32, len(raw)/4)
		for i := range c.Samples {
			c.Samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
		}
	}
	if c.Duration() < minRecord.Seconds() {
		return c, fmt.Errorf("it is too short: at least %d seconds are needed", int(minRecord.Seconds()))
	}
	return c, nil
}

// decode reads what MyGo knows, mixed down to one channel.
func decode(name string) (sound.Clip, error) {
	f, err := os.Open(name)
	if err != nil {
		return sound.Clip{}, err
	}
	defer f.Close()
	d, _, err := audio.NewDecoder(f)
	if err != nil {
		return sound.Clip{}, err
	}
	n := d.Channels()
	c := sound.Clip{Rate: d.SampleRate()}
	buf := make([]float32, n*(1<<14))
	for len(c.Samples) < int(maxOpen.Seconds())*c.Rate {
		k, err := d.Read(buf)
		for i := 0; i+n <= k; i += n {
			var sum float32
			for _, v := range buf[i : i+n] {
				sum += v
			}
			c.Samples = append(c.Samples, sum/float32(n))
		}
		if err == io.EOF || err == nil && k == 0 {
			return c, nil
		}
		if err != nil {
			return c, err
		}
	}
	return c, nil
}

// inName finds a date and time in a file's name, as recorders and phones put
// there: 20240408_180900, 2026-12-23 14.05.33 and the like.
var inName = regexp.MustCompile(`(20\d\d)[-_.]?([01]\d)[-_.]?([0-3]\d)[-_ T.]*(?:at )?([0-2]\d)[-_.:h]?([0-5]\d)[-_.:m]?([0-5]\d)`)

// Prefer explicit offsets to the computer's local zone. Require a full
// timestamp so a numeric file counter cannot turn into a time zone.
var zonedName = regexp.MustCompile(`20\d{2}-\d{2}-\d{2}T\d{2}[:-]\d{2}[:-]\d{2}(?:[.]\d{1,9})?(?:Z|[+-]\d{2}:\d{2})(?:$|[._ ])`)
var pixelName = regexp.MustCompile(`^PXL_(\d{8}_\d{9})(?:$|[._ ])`)

// madeAt guesses when a file's recording began, and says what from.
func madeAt(name string, length time.Duration) (time.Time, string) {
	base := filepath.Base(name)
	if m := zonedName.FindString(base); m != "" {
		// Portable file names often replace the time colons with dashes.
		if m[13] == '-' && m[16] == '-' {
			m = m[:13] + ":" + m[14:16] + ":" + m[17:]
		}
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimRight(m, "._ ")); err == nil {
			return t.Local(), "the file's name"
		}
	}
	// Pixel appends three UTC milliseconds directly to the seconds.
	if m := pixelName.FindStringSubmatch(base); m != nil {
		if t, err := time.Parse("20060102_150405.000", m[1][:15]+"."+m[1][15:]); err == nil {
			return t.Local(), "the file's name"
		}
	}
	if m := inName.FindStringSubmatch(base); m != nil {
		zone := time.Local
		if strings.HasPrefix(base, "PXL_") { // Pixel phones name by universal time
			zone = time.UTC
		}
		if t, err := time.ParseInLocation("20060102150405", strings.Join(m[1:], ""), zone); err == nil {
			return t.Local(), "the file's name"
		}
	}
	if out, err := exec.Command("ffprobe", "-v", "quiet", "-of", "json", "-show_entries", "format_tags=creation_time", "file:"+name).Output(); err == nil {
		var p struct {
			Format struct {
				Tags struct {
					Made time.Time `json:"creation_time"`
				}
			}
		}
		if json.Unmarshal(out, &p) == nil && p.Format.Tags.Made.Year() > 2000 {
			return p.Format.Tags.Made.Local(), "what the file says"
		}
	}
	if st, err := os.Stat(name); err == nil {
		return st.ModTime().Add(-length), "when the file was saved"
	}
	return time.Now().Add(-length), ""
}

// sureness is how far off the time of a recording may be.
var sureness = []struct {
	name  string
	slack float64 // seconds
}{
	{"to 1 second", 1},
	{"to 5 seconds", 5},
	{"to 10 seconds", 10},
	{"to 2 minutes", 120},
	{"to 10 minutes", 600},
	{"to half an hour", 1800},
	{toTheDay, day / 2},
}

const (
	day      = 24 * 3600.0
	toTheDay = "to the day"

	clearestHour = "the hour with the clearest aircraft"
	chosenHour   = "an hour I choose"

	nearHere = "around New York and New Jersey"
	anywhere = "anywhere in the world"
)

func chooseFile() (string, error) {
	names, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: "Open a recording",
		Filters: []mygo.FileFilter{
			{Name: "Sound and video", MIMETypes: []string{"audio/*", "video/*"}},
			{Name: "All files", Extensions: []string{"*"}},
		},
	})
	if err != nil || len(names) == 0 {
		return "", err
	}
	return names[0], nil
}

// pick lets the player choose a recording.
func (a *app) pick() {
	go func() {
		name, err := a.choose()
		if err != nil {
			a.post(func() { a.message.Set("Opening a file: " + err.Error()) })
		} else if name != "" {
			a.load(name)
		}
	}()
}

// load reads a recording and asks when it was made. It runs off the UI thread.
func (a *app) load(name string) {
	ctx, cancel := context.WithCancel(context.Background())
	a.post(func() {
		a.clear()
		a.cancel = cancel
		a.phase.Set(preparing)
		a.message.Set("Reading " + filepath.Base(name))
	})
	clip, err := openAudio(ctx, name)
	at, from := madeAt(name, time.Duration(clip.Duration()*float64(time.Second)))
	a.post(func() {
		if ctx.Err() != nil {
			return
		}
		a.phase.Set(idle)
		if err != nil {
			a.message.Set(filepath.Base(name) + ": " + err.Error())
			return
		}
		a.message.Set("")
		a.clip, a.from = clip, from
		a.begin.Set(0)
		a.hour.Set(clearestHour)
		a.when.Set(at)
		a.seconds.Set(float64(at.Second()) + float64(at.Nanosecond()/1e6)/1000)
		a.opened.Set(filepath.Base(name))
	})
}

// stated is the time the player settled on.
func (a *app) stated() time.Time {
	return withSeconds(a.when.Peek(), a.seconds.Peek())
}

// Keep the selected occurrence of a repeated local minute during a
// daylight-saving transition. Rebuilding the wall time can shift it an hour.
func withSeconds(t time.Time, seconds float64) time.Time {
	offset := time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond())
	return t.Add(time.Duration(math.Round(seconds*1000))*time.Millisecond - offset)
}

// excerpt is what is searched of a clip: from that many seconds into it, as far as
// maxRecord.
func excerpt(c sound.Clip, from float64) sound.Clip {
	last := max(0, len(c.Samples)-int(minRecord.Seconds())*c.Rate)
	i := min(max(0, int(from*float64(c.Rate))), last)
	c.Samples = c.Samples[i:min(len(c.Samples), i+int(maxRecord.Seconds())*c.Rate)]
	c.Start += float64(i) / float64(c.Rate)
	return c
}

// search looks for where the opened recording was made, around the time stated.
func (a *app) search() {
	name, slack := a.opened.Peek(), 0.0
	for _, w := range sureness {
		if w.name == a.how.Peek() {
			slack = w.slack
		}
	}
	clip, world := a.clip, a.where.Peek() == anywhere
	at := a.stated()
	if slack == day/2 { // whatever the time says
		at = time.Date(at.Year(), at.Month(), at.Day(), 12, 0, 0, 0, at.Location())
	}
	clip.Start = float64(at.UnixMilli()) / 1000
	long, chosen, from := clip.Duration() > maxRecord.Seconds(), a.hour.Peek() == chosenHour, a.begin.Peek()*60
	a.opened.Set("")
	a.clip = sound.Clip{}
	a.clear()
	a.phase.Set(preparing)
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	tell := func(text string) {
		a.post(func() {
			if ctx.Err() == nil {
				a.message.Set(text)
			}
		})
	}
	go func() {
		if long && !chosen {
			var err error
			from, _, err = solver.Busiest(ctx, clip, maxRecord.Seconds(), func(f float64) {
				tell(fmt.Sprintf("Listening for aircraft in the whole recording: %d%%", int(f*100)))
			})
			if err != nil {
				return // canceled
			}
		}
		if clip = excerpt(clip, from); long {
			name += ", the part from " + clock(from) + " on"
		}
		from, to := clip.Start-slack-solver.Before, clip.Start+clip.Duration()+slack+15
		// Overlap short recordings with traffic and weather retrieval.
		// A buffered result lets the worker finish on cancellation or error.
		// Avoid holding an hour's spectrogram while waiting for the network.
		var ready chan measuredClip
		if clip.Duration() <= 5*60 {
			ready = make(chan measuredClip, 1)
			go func() { ready <- measureClip(clip) }()
		}
		tracks, exact, sky, err := a.flightsOf(ctx, from, to, world, tell)
		if err != nil {
			a.post(func() {
				if ctx.Err() == nil {
					a.phase.Set(idle)
					a.message.Set("Flights: " + err.Error() + ".")
				}
			})
			return
		}
		a.post(func() {
			if ctx.Err() == nil {
				a.message.Set("")
				a.sky, a.file = sky, name
				if world {
					a.skies = weather.NewWorld(ctx, time.Unix(int64(from), 0).Add(-time.Hour), time.Unix(int64(to), 0).Add(2*time.Hour))
				}
			}
		})
		if ctx.Err() == nil {
			round := game.Round{Clip: clip, Tracks: tracks, Slack: slack, World: world, Exact: exact}
			if ready == nil {
				a.open(round)
				return
			}
			select {
			case m := <-ready:
				if ctx.Err() == nil {
					a.showRound(round, m)
				}
			case <-ctx.Done():
			}
		}
	}()
}

// flightsOf returns what flew from one unix time to another, and the weather if
// it is not that of the last hours, which the app has. exact is as flights.Quick has it.
func (a *app) flightsOf(ctx context.Context, from, to float64, world bool, tell func(string)) (tracks []flights.Track, exact flights.Exact, sky *weather.Weather, err error) {
	now := float64(a.wall().Unix())
	if from > now {
		return nil, nil, nil, errors.New("that time has not come yet")
	}
	first, last := a.store.Span()
	if !world && !first.IsZero() && from >= float64(first.Unix()) && min(to, now-10) <= float64(last.Unix()) {
		if tracks := a.store.Between(from, to); len(tracks) > 0 {
			return tracks, exact, nil, nil
		}
	}
	tell("Looking for that day's flights")
	// The weather of an old day is slow to come too, so ask for it right away.
	type reply struct {
		w   *weather.Weather
		err error
	}
	air := make(chan reply, 1)
	if !world {
		go func() {
			w, err := weather.FetchRegional(ctx, a.dir, time.Unix(int64(from), 0).Add(-time.Hour), time.Unix(int64(to), 0).Add(2*time.Hour))
			air <- reply{w, err}
		}()
	}
	shown := -1
	tracks, exact, err = flights.Quick(ctx, a.dir, world, from, to, func(f float64) {
		if p := int(f * 100); p != shown {
			shown = p
			tell(fmt.Sprintf("Getting where everyone flew at that time: %d%%", p))
		}
	})
	if err != nil {
		if errors.Is(err, flights.ErrNotArchived) && now-to < 36*3600 {
			err = errors.New("this app was not running then, and that day is not in the public archive yet. Try again tomorrow")
			if world {
				err = errors.New("the world's flights of that day are not public yet. Try again tomorrow, or look around New York only")
			}
		}
		return nil, nil, nil, err
	}
	if len(tracks) == 0 {
		return nil, nil, nil, errors.New("none are known around here at that time")
	}
	if world {
		return tracks, exact, nil, nil
	}
	tell("Getting that day's weather")
	got := <-air
	if got.err != nil && ctx.Err() == nil {
		a.post(func() { a.air.Set("No weather data for that day: the answer will be less exact.") })
	}
	return tracks, exact, got.w, ctx.Err()
}
