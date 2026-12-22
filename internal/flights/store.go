// Package flights collects live aircraft positions and keeps the last six hours.
package flights

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Window is how far back flights are kept.
const Window = 6 * time.Hour

const (
	segmentLen = 10 * time.Minute
	recordSize = 36
	// maxAltitude drops cruising jets, which no solver step uses.
	maxAltitude = 6100.0 // metres
)

// Point is one reported position. Altitude is metres above sea level and
// velocity metres per second, east, north and up.
type Point struct {
	T          float64 // unix seconds
	Lat, Lon   float64
	Alt        float32
	VE, VN, VU float32
}

// Meta describes an airframe.
type Meta struct {
	Type     string
	Category string
	Callsign string
}

// Track is one aircraft's points, oldest first.
type Track struct {
	Hex    uint32
	Meta   Meta
	Points []Point
}

// ID is the aircraft's address as printed on tracking sites.
func (t Track) ID() string { return fmt.Sprintf("%06x", t.Hex) }

// Name is what to call the aircraft on screen.
func (t Track) Name() string {
	if t.Meta.Callsign != "" {
		return t.Meta.Callsign
	}
	return t.ID()
}

// Store holds the rolling window in memory and mirrors it to segment files, so
// a restart, or a second process reading along, sees the same flights.
type Store struct {
	dir string

	mu     sync.RWMutex
	tracks map[uint32]*Track
	latest float64
	oldest float64

	file      *os.File
	fileStart int64
	metaFile  *os.File
	offsets   map[string]int64 // bytes of each file already loaded
}

// DefaultDir is where the app keeps its data.
func DefaultDir() (string, error) {
	if d := os.Getenv("GEOGUESSER_DATA"); d != "" {
		return d, nil
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "geoguesser"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "geoguesser"), nil
}

// Open loads whatever of the window is on disk.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "flights"), 0o755); err != nil {
		return nil, err
	}
	s := &Store{dir: filepath.Join(dir, "flights"), tracks: map[uint32]*Track{}, offsets: map[string]int64{}}
	return s, s.Refresh(time.Now())
}

// Refresh reads what another process appended since the last call.
func (s *Store) Refresh(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadMeta(); err != nil {
		return err
	}
	names, err := filepath.Glob(filepath.Join(s.dir, "*.seg"))
	if err != nil {
		return err
	}
	sort.Strings(names)
	cut := now.Add(-Window)
	for _, name := range names {
		start, ok := segmentStart(name)
		if !ok || time.Unix(start, 0).Add(segmentLen).Before(cut) {
			continue
		}
		if err := s.loadSegment(name); err != nil {
			return err
		}
	}
	s.trim(cut)
	return nil
}

func segmentStart(name string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSuffix(filepath.Base(name), ".seg"), 10, 64)
	return n, err == nil
}

func (s *Store) loadSegment(name string) error {
	f, err := os.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(s.offsets[name], io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(f, 1<<20)
	var b [recordSize]byte
	for {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			// A partial record is one still being written: read it next time.
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		hex, p := decode(b[:])
		s.insert(hex, p)
		s.offsets[name] += recordSize
	}
}

func (s *Store) loadMeta() error {
	name := filepath.Join(s.dir, "aircraft.tsv")
	f, err := os.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(s.offsets[name], io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil
		}
		s.offsets[name] += int64(len(line))
		c := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(c) != 4 {
			continue
		}
		if hex, err := strconv.ParseUint(c[0], 16, 32); err == nil {
			s.track(uint32(hex)).Meta = Meta{c[1], c[2], c[3]}
		}
	}
}

func (s *Store) track(hex uint32) *Track {
	t := s.tracks[hex]
	if t == nil {
		t = &Track{Hex: hex}
		s.tracks[hex] = t
	}
	return t
}

// insert reports whether p is news: feeds repeat a position until a newer one.
func (s *Store) insert(hex uint32, p Point) bool {
	t := s.track(hex)
	if n := len(t.Points); n > 0 && p.T-t.Points[n-1].T < 0.5 {
		return false
	}
	t.Points = append(t.Points, p)
	s.latest = max(s.latest, p.T)
	if s.oldest == 0 || p.T < s.oldest {
		s.oldest = p.T
	}
	return true
}

func (s *Store) trim(cut time.Time) {
	c := float64(cut.UnixMilli()) / 1000
	s.oldest = 0
	for _, t := range s.tracks {
		i := sort.Search(len(t.Points), func(i int) bool { return t.Points[i].T >= c })
		if i > 0 {
			// Copy, so snapshots keep theirs and the old array can go.
			t.Points = append([]Point(nil), t.Points[i:]...)
		}
		if len(t.Points) > 0 && (s.oldest == 0 || t.Points[0].T < s.oldest) {
			s.oldest = t.Points[0].T
		}
	}
}

// Sighting is one aircraft in one poll.
type Sighting struct {
	Hex   uint32
	Meta  Meta
	Point Point
}

// Add stores a poll in memory and on disk.
func (s *Store) Add(now time.Time, batch []Sighting) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.rotate(now); err != nil {
		return err
	}
	var buf []byte
	var meta strings.Builder
	for _, a := range batch {
		if a.Point.Alt > maxAltitude {
			continue
		}
		t := s.track(a.Hex)
		if a.Meta != (Meta{}) && t.Meta != a.Meta {
			t.Meta = a.Meta
			fmt.Fprintf(&meta, "%06x\t%s\t%s\t%s\n", a.Hex, clean(a.Meta.Type), clean(a.Meta.Category), clean(a.Meta.Callsign))
		}
		if s.insert(a.Hex, a.Point) {
			buf = encode(buf, a.Hex, a.Point)
		}
	}
	if _, err := s.file.Write(buf); err != nil {
		return err
	}
	_, err := s.metaFile.WriteString(meta.String())
	return err
}

func clean(s string) string { return strings.NewReplacer("\t", " ", "\n", " ").Replace(s) }

func (s *Store) rotate(now time.Time) error {
	start := now.Truncate(segmentLen).Unix()
	if s.file != nil && start == s.fileStart {
		return nil
	}
	if s.metaFile == nil {
		f, err := os.OpenFile(filepath.Join(s.dir, "aircraft.tsv"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		s.metaFile = f
	}
	name := filepath.Join(s.dir, fmt.Sprintf("%d.seg", start))
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	// A crash can leave half a record, which would shift all that follow.
	st, err := f.Stat()
	if err == nil {
		whole := st.Size() / recordSize * recordSize
		if err = f.Truncate(whole); err == nil {
			_, err = f.Seek(whole, io.SeekStart)
		}
	}
	if err != nil {
		f.Close()
		return err
	}
	if s.file != nil {
		s.file.Close()
	}
	s.file, s.fileStart = f, start
	cut := now.Add(-Window)
	s.trim(cut)
	names, _ := filepath.Glob(filepath.Join(s.dir, "*.seg"))
	for _, n := range names {
		if t, ok := segmentStart(n); ok && time.Unix(t, 0).Add(segmentLen).Before(cut) {
			os.Remove(n)
			delete(s.offsets, n)
		}
	}
	return nil
}

// Close closes the segment being written.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file != nil {
		s.file.Close()
		s.file = nil
	}
	if s.metaFile != nil {
		s.metaFile.Close()
		s.metaFile = nil
	}
}

// Span is the time covered by the window, zero while it is empty.
func (s *Store) Span() (from, to time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.latest == 0 {
		return
	}
	return unix(s.oldest), unix(s.latest)
}

// Between returns the tracks with points from a to b, unix seconds. The points
// are shared: treat them as read-only.
func (s *Store) Between(a, b float64) []Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Track
	for _, t := range s.tracks {
		i := sort.Search(len(t.Points), func(i int) bool { return t.Points[i].T >= a })
		j := sort.Search(len(t.Points), func(i int) bool { return t.Points[i].T > b })
		if j > i {
			out = append(out, Track{t.Hex, t.Meta, t.Points[i:j:j]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hex < out[j].Hex })
	return out
}

func unix(t float64) time.Time { return time.UnixMilli(int64(t * 1000)) }

func encode(b []byte, hex uint32, p Point) []byte {
	le := binary.LittleEndian
	b = le.AppendUint32(b, hex)
	b = le.AppendUint64(b, uint64(int64(math.Round(p.T*1000))))
	b = le.AppendUint32(b, uint32(int32(math.Round(p.Lat*1e7))))
	b = le.AppendUint32(b, uint32(int32(math.Round(p.Lon*1e7))))
	for _, v := range [...]float32{p.Alt, p.VE, p.VN, p.VU} {
		b = le.AppendUint32(b, math.Float32bits(v))
	}
	return b
}

func decode(b []byte) (uint32, Point) {
	le := binary.LittleEndian
	f := func(i int) float32 { return math.Float32frombits(le.Uint32(b[i:])) }
	return le.Uint32(b), Point{
		T:   float64(int64(le.Uint64(b[4:]))) / 1000,
		Lat: float64(int32(le.Uint32(b[12:]))) / 1e7,
		Lon: float64(int32(le.Uint32(b[16:]))) / 1e7,
		Alt: f(20), VE: f(24), VN: f(28), VU: f(32),
	}
}
