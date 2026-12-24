package flights

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"geoguesser/internal/geo"
)

// ErrNotArchived means the day's flights are not public yet, or never were.
var ErrNotArchived = errors.New("the flights of that day are not in the public archive; a day is added early on the next")

const (
	// ReportGap separates observed stretches of a flight, in seconds.
	ReportGap = 25.0
	// MaxBridge limits how far apart two reports may be to test a
	// straight-line hypothesis for an otherwise missing flight.
	MaxBridge = 180.0

	// margin is how far outside the region flights are kept, in degrees.
	margin = 0.3
	// daysKept is how many days stay on disk.
	daysKept = 4
)

// Archive returns the flights over the region from a to b, unix seconds, from
// adsb.lol's public archive. A day not on disk yet is some gigabytes to go
// through, of which only what flew here is kept. Only the date is sent.
// The result can include one isolated report outside each end of the
// interval to bracket a gap. These reports are separate from observed paths.
func Archive(ctx context.Context, dir string, a, b float64, progress func(float64)) ([]Track, error) {
	r := geo.Region
	return archive(ctx, dir, keep{box: geo.Box{South: r.South - margin, West: r.West - margin, North: r.North + margin, East: r.East + margin}}, a, b, progress)
}

// ArchiveWorld is Archive for everywhere. Of the day, only that time is kept.
func ArchiveWorld(ctx context.Context, dir string, a, b float64, progress func(float64)) ([]Track, error) {
	return archive(ctx, dir, worldFrom(a, b), a, b, progress)
}

func worldFrom(a, b float64) keep {
	const step = 1800 // a little more, so that a second try with another time can do with it
	return keep{box: geo.World, world: true, from: math.Floor(a/step) * step, to: math.Ceil(b/step) * step}
}

// keep is what to keep of a day.
type keep struct {
	box      geo.Box
	world    bool
	from, to float64 // unix seconds, only for the world
}

func (k keep) name(d time.Time) string {
	if k.world {
		return fmt.Sprintf("%s world %.0f %.0f.flights", d.Format(time.DateOnly), k.from, k.to)
	}
	r := geo.Region
	return fmt.Sprintf("%s %.1f %.1f %.1f %.1f.flights", d.Format(time.DateOnly), r.South, r.West, r.North, r.East)
}

// find looks for a file that has all this, which for the world may be of longer.
func (k keep) find(dir string, d time.Time) string {
	names, _ := filepath.Glob(filepath.Join(dir, d.Format(time.DateOnly)+" world *.flights"))
	for _, n := range names {
		var from, to float64
		if _, err := fmt.Sscanf(filepath.Base(n)[len(time.DateOnly):], " world %f %f.flights", &from, &to); err == nil && k.world && from <= k.from && to >= k.to {
			return n
		}
	}
	return filepath.Join(dir, k.name(d))
}

func archive(ctx context.Context, dir string, k keep, a, b float64, progress func(float64)) ([]Track, error) {
	days := daysOf(a, b)
	if len(days) > 2 {
		return nil, errors.New("more than two days of flights were asked for")
	}
	var all []Track
	for i, d := range days {
		tracks, err := day(ctx, filepath.Join(dir, "archive"), k, d, func(f float64) {
			if progress != nil {
				progress((float64(i) + f) / float64(len(days)))
			}
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.Format(time.DateOnly), err)
		}
		all = append(all, tracks...)
	}
	return cutTracks(all, a, b, !k.world), nil
}

// within cuts tracks to a time, and joins those of one aircraft.
func within(all []Track, a, b float64) []Track {
	return cutTracks(all, a, b, false)
}

// Keep isolated endpoints of gaps for regional archives only. No
// additional days are fetched. A lone report cannot form a normal path.
func cutTracks(all []Track, a, b float64, bracket bool) []Track {
	merged := map[uint32]*Track{}
	for _, t := range all {
		from, _ := slices.BinarySearchFunc(t.Points, a, func(p Point, t float64) int { return compare(p.T, t) })
		to, _ := slices.BinarySearchFunc(t.Points, b, func(p Point, t float64) int { return compare(p.T, t) })
		if bracket {
			separated := func(i int) bool {
				if i <= 0 || i >= len(t.Points) {
					return false
				}
				gap := t.Points[i].T - t.Points[i-1].T
				return gap > ReportGap && gap <= MaxBridge
			}
			if separated(from) {
				from--
			}
			if separated(to) {
				to++
			}
		}
		if to <= from {
			continue
		}
		m := merged[t.Hex]
		if m == nil {
			m = &Track{Hex: t.Hex, Meta: t.Meta}
			merged[t.Hex] = m
		}
		m.Points = append(m.Points, t.Points[from:to]...)
	}
	var out []Track
	for _, t := range merged {
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b Track) int { return compare(float64(a.Hex), float64(b.Hex)) })
	return out
}

func compare(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// day reads a day from disk, or else from the archive.
func day(ctx context.Context, dir string, k keep, d time.Time, progress func(float64)) ([]Track, error) {
	have := k.find(dir, d)
	if t, err := readDay(have); err == nil {
		now := time.Now()
		os.Chtimes(have, now, now) // the latest used are kept
		return t, nil
	}
	name := filepath.Join(dir, k.name(d))
	parts, err := assets(ctx, d)
	if err != nil {
		return nil, err
	}
	tracks, err := fetchDay(ctx, parts, k, progress)
	if err != nil {
		return nil, err
	}
	if err := writeDay(name, tracks); err != nil {
		return nil, err
	}
	tidy(dir)
	return tracks, nil
}

func tidy(dir string) { keepNewest(dir, "*.flights", daysKept) }

// keepNewest removes all but the last used files of a kind.
func keepNewest(dir, kind string, n int) {
	names, _ := filepath.Glob(filepath.Join(dir, kind))
	used := func(n string) int64 {
		if st, err := os.Stat(n); err == nil {
			return st.ModTime().UnixNano()
		}
		return 0
	}
	slices.SortFunc(names, func(a, b string) int { return compare(float64(used(b)), float64(used(a))) })
	for _, n := range names[min(n, len(names)):] {
		os.Remove(n)
	}
}

type asset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
}

// release is where the parts of a day's archive are listed. Tests have their own.
var release = func(d time.Time, from string) string {
	return fmt.Sprintf("https://api.github.com/repos/adsblol/globe_history_%d/releases/tags/v%s-planes-readsb-%s", d.Year(), d.Format("2006.01.02"), from)
}

// assets finds the parts that a day's archive was cut into.
func assets(ctx context.Context, d time.Time) ([]asset, error) {
	for _, from := range []string{"prod-0", "prod-0tmp", "staging-0"} {
		res, err := get(ctx, release(d, from), 0)
		if err != nil {
			return nil, err
		}
		var listed struct{ Assets []asset }
		err = json.NewDecoder(res.Body).Decode(&listed)
		res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			continue
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("flight archive: %s", res.Status)
		}
		if err != nil {
			return nil, err
		}
		parts := slices.DeleteFunc(listed.Assets, func(a asset) bool { return !strings.Contains(a.Name, ".tar") })
		slices.SortFunc(parts, func(a, b asset) int { return strings.Compare(a.Name, b.Name) })
		if len(parts) > 0 {
			return parts, nil
		}
	}
	return nil, ErrNotArchived
}

func get(ctx context.Context, url string, from int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if from > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	}
	return http.DefaultClient.Do(req)
}

// stream reads the parts as the one file they are, taking up again where a
// connection drops.
type stream struct {
	ctx    context.Context
	parts  []asset
	body   io.ReadCloser
	at     int64 // in the first of parts
	fails  int
	total  int64
	report func(done int64)
}

func (s *stream) Read(b []byte) (int, error) {
	for {
		if err := s.ctx.Err(); err != nil {
			return 0, err
		}
		if len(s.parts) == 0 {
			return 0, io.EOF
		}
		p := s.parts[0]
		if s.at >= p.Size {
			s.Close()
			s.parts, s.at = s.parts[1:], 0
			continue
		}
		var err error
		if s.body == nil {
			var res *http.Response
			if res, err = get(s.ctx, p.URL, s.at); err == nil {
				want := http.StatusOK
				if s.at > 0 {
					want = http.StatusPartialContent
				}
				if s.body = res.Body; res.StatusCode != want {
					s.Close()
					err = fmt.Errorf("flight archive: %s", res.Status)
				}
			}
		}
		if err == nil {
			var n int
			n, err = s.body.Read(b)
			s.at += int64(n)
			if s.total += int64(n); n > 0 {
				s.fails = 0
				s.report(s.total)
				return n, nil
			}
			if err == nil {
				continue
			}
		}
		s.Close()
		if s.fails++; s.fails > 5 {
			return 0, fmt.Errorf("flight archive: %w", err)
		}
		select {
		case <-s.ctx.Done():
		case <-time.After(time.Duration(s.fails) * time.Second):
		}
	}
}

func (s *stream) Close() {
	if s.body != nil {
		s.body.Close()
		s.body = nil
	}
}

func fetchDay(ctx context.Context, parts []asset, k keep, progress func(float64)) ([]Track, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var size int64
	for _, p := range parts {
		size += p.Size
	}
	in := &stream{ctx: ctx, parts: parts, report: func(n int64) { progress(float64(n) / float64(size)) }}
	defer in.Close()
	files := make(chan []byte, 64)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		all  []traced
		seen int
	)
	for range archiveWorkers {
		wg.Go(func() {
			for raw := range files {
				t, ok := parseTrace(raw, k)
				if ok {
					mu.Lock()
					all = append(all, t)
					mu.Unlock()
				}
			}
		})
	}
	r := tar.NewReader(bufio.NewReaderSize(in, 4<<20))
	var err error
	for {
		var h *tar.Header
		if h, err = r.Next(); err != nil {
			break
		}
		if !strings.Contains(h.Name, "trace_full_") {
			continue
		}
		raw := make([]byte, h.Size)
		if _, err = io.ReadFull(r, raw); err != nil {
			break
		}
		seen++
		files <- raw
	}
	close(files)
	wg.Wait()
	if err != io.EOF {
		return nil, err
	}
	if seen == 0 {
		return nil, errors.New("flight archive: no flights in it")
	}
	return settle(all), nil
}

// archiveWorkers is how many cores unpack the archive.
const archiveWorkers = 4

// traced is a track whose altitudes are still by pressure where up is NaN.
type traced struct {
	Track
	off  float64 // metres that GPS altitudes are above pressure ones, NaN if unknown
	gps  []bool  // for each point, whether its altitude is a GPS one
	both []above // some of its altitudes that are known both ways
}

// settle corrects pressure altitudes, which assume standard air, by what
// aircraft that report both show: their own, or else the day's.
func settle(all []traced) []Track {
	var offs []float64
	for _, t := range all {
		if !math.IsNaN(t.off) {
			offs = append(offs, t.off)
		}
	}
	usual := 0.0
	if len(offs) > 0 {
		slices.Sort(offs)
		usual = offs[len(offs)/2]
	}
	var out []Track
	for _, t := range all {
		if math.IsNaN(t.off) {
			t.off = usual
		}
		for i := range t.Points {
			if !t.gps[i] {
				t.Points[i].Alt += float32(t.off)
			}
		}
		out = append(out, t.Track)
	}
	slices.SortFunc(out, func(a, b Track) int { return compare(float64(a.Hex), float64(b.Hex)) })
	return out
}

// parseTrace reads one aircraft's day as readsb writes it. Most never came near,
// so positions are looked at first and the rest only where it counts.
func parseTrace(raw []byte, k keep) (traced, bool) {
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		z, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return traced{}, false
		}
		if raw, err = io.ReadAll(z); err != nil {
			return traced{}, false
		}
	}
	i := bytes.Index(raw, []byte(`"trace"`))
	if i < 0 {
		return traced{}, false
	}
	_, list, _ := bytes.Cut(raw[i:], []byte{'['})
	var near [][]byte
	// The time the rest is counted from, for which nothing else need be read.
	zero := 0.0
	if k.world {
		_, after, ok := bytes.Cut(raw[:i], []byte(`"timestamp":`))
		if !ok {
			return traced{}, false
		}
		num, _, _ := bytes.Cut(after, []byte{','})
		zero, _ = strconv.ParseFloat(string(bytes.TrimSpace(num)), 64)
	}
	r := k.box
	for {
		row, rest := nextRow(list)
		if row == nil {
			break
		}
		list = rest
		c := bytes.SplitN(row[1:], []byte{','}, 4)
		if len(c) < 4 {
			continue
		}
		if k.world {
			dt, err := strconv.ParseFloat(string(bytes.TrimSpace(c[0])), 64)
			if err != nil || zero+dt < k.from {
				continue
			}
			if zero+dt > k.to {
				break // they are in order
			}
		}
		lat, err1 := strconv.ParseFloat(string(bytes.TrimSpace(c[1])), 64)
		lon, err2 := strconv.ParseFloat(string(bytes.TrimSpace(c[2])), 64)
		if err1 == nil && err2 == nil && lat >= r.South && lat <= r.North && lon >= r.West && lon <= r.East {
			near = append(near, row)
		}
	}
	if len(near) < 3 {
		return traced{}, false
	}
	var head struct {
		ICAO      string
		T         string
		Timestamp float64
	}
	// All but the trace, which is by far the most of it.
	j := bytes.Index(raw, []byte(`"trace"`))
	if json.Unmarshal(append(append([]byte{}, raw[:j]...), `"end":0}`...), &head) != nil || head.Timestamp == 0 {
		if json.Unmarshal(raw, &head) != nil {
			return traced{}, false
		}
	}
	hex, err := strconv.ParseUint(strings.TrimPrefix(head.ICAO, "~"), 16, 32)
	if err != nil {
		return traced{}, false
	}
	t := traced{Track: Track{Hex: uint32(hex), Meta: Meta{Type: head.T}}, off: math.NaN()}
	var offs []float64
	for _, row := range near {
		var c []json.RawMessage
		if json.Unmarshal(row, &c) != nil || len(c) < 8 {
			continue
		}
		num := func(i int) (float64, bool) {
			if i >= len(c) {
				return 0, false
			}
			v, err := strconv.ParseFloat(string(c[i]), 64)
			return v, err == nil
		}
		if len(c) > 8 && len(c[8]) > 4 && (t.Meta.Callsign == "" || t.Meta.Category == "") {
			var more struct{ Flight, Category string }
			if json.Unmarshal(c[8], &more) == nil {
				if t.Meta.Callsign == "" {
					t.Meta.Callsign = strings.TrimSpace(more.Flight)
				}
				if t.Meta.Category == "" {
					t.Meta.Category = more.Category
				}
			}
		}
		dt, ok0 := num(0)
		lat, _ := num(1)
		lon, _ := num(2)
		press, ok1 := num(3) // or "ground"
		gs, ok2 := num(4)
		course, ok3 := num(5)
		gps, ok4 := num(10)
		if !ok0 || !ok2 || !ok3 || !ok1 && !ok4 || bytes.Contains(c[3], []byte("ground")) {
			continue
		}
		alt := press
		if ok4 {
			if alt = gps; ok1 {
				offs = append(offs, (gps-press)*feet)
				if len(offs)%16 == 1 && press*feet < maxAltitude {
					t.both = append(t.both, above{float32(math.Mod(head.Timestamp+dt, 24*3600)), float32(lat), float32(lon), float32(press * feet), float32((gps - press) * feet)})
				}
			}
		}
		if alt*feet > maxAltitude {
			continue
		}
		rate, _ := num(7)
		at := head.Timestamp + dt
		if n := len(t.Points); n > 0 && at-t.Points[n-1].T < 0.5 {
			continue
		}
		sin, cos := math.Sincos(course * math.Pi / 180)
		v := gs * knots
		t.Points = append(t.Points, Point{T: at, Lat: lat, Lon: lon, Alt: float32(alt*feet - geo.SeaLevel(geo.LatLon{Lat: lat, Lon: lon})),
			VE: float32(v * sin), VN: float32(v * cos), VU: float32(rate * feet / 60)})
		t.gps = append(t.gps, ok4)
	}
	if len(offs) > 0 {
		slices.Sort(offs)
		t.off = offs[len(offs)/2]
	}
	return t, len(t.Points) >= 3
}

// nextRow cuts the next [...] off a list of them, nil at its end.
func nextRow(b []byte) (row, rest []byte) {
	from, depth, quoted := -1, 0, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if quoted {
			if c == '\\' {
				i++
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '[', '{':
			if depth == 0 {
				from = i
			}
			depth++
		case ']', '}':
			if depth == 0 {
				return nil, nil
			}
			if depth--; depth == 0 {
				return b[from : i+1], b[i+1:]
			}
		}
	}
	return nil, nil
}

func writeDay(name string, tracks []Track) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), "new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails once renamed
	w := bufio.NewWriterSize(f, 1<<20)
	var buf []byte
	for _, t := range tracks {
		fmt.Fprintf(w, "%06x\t%s\t%s\t%s\t%d\n", t.Hex, clean(t.Meta.Type), clean(t.Meta.Category), clean(t.Meta.Callsign), len(t.Points))
		buf = buf[:0]
		for _, p := range t.Points {
			buf = encode(buf, t.Hex, p)
		}
		w.Write(buf)
	}
	if err := errors.Join(w.Flush(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

func readDay(name string) ([]Track, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	var out []Track
	var b [recordSize]byte
	for {
		line, err := r.ReadString('\n')
		if err == io.EOF && line == "" {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		c := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(c) != 5 {
			return nil, errors.New("damaged flight file")
		}
		hex, err1 := strconv.ParseUint(c[0], 16, 32)
		n, err2 := strconv.Atoi(c[4])
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		t := Track{Hex: uint32(hex), Meta: Meta{c[1], c[2], c[3]}, Points: make([]Point, 0, n)}
		for range n {
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return nil, err
			}
			_, p := decode(b[:])
			t.Points = append(t.Points, p)
		}
		out = append(out, t)
	}
}
