package flights

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"geoguesser/internal/geo"
)

const (
	halfHour  = 1800
	heatsKept = 96 // half hours of positions that stay on disk, of some 20 MB each
	notesKept = 60 // days of which it stays known where things are, and a few aircraft
)

var errNoHeats = errors.New("flight archive: no positions by the half hour in it")

// Exact gets the full tracks of a few aircraft, by address.
type Exact func(ctx context.Context, who []uint32, progress func(float64)) ([]Track, error)

// Quick returns the flights from a to b, unix seconds, over the region or all the
// world, from as little of the public archive as will do: positions every ten
// seconds, whose moments are only known to a second or so. Which aircraft can be
// ruled out they tell, and exact then gets the others. It is nil if the
// tracks are exact already, as those are of a day on disk.
func Quick(ctx context.Context, dir string, world bool, a, b float64, progress func(float64)) (tracks []Track, exact Exact, err error) {
	r := geo.Region
	k := keep{box: geo.Box{South: r.South - margin, West: r.West - margin, North: r.North + margin, East: r.East + margin}}
	get := Archive
	if world {
		k = worldFrom(a, b)
		get = ArchiveWorld
	}
	dir = filepath.Join(dir, "archive")
	if have := func() bool {
		for _, d := range daysOf(a, b) {
			if _, err := os.Stat(k.find(dir, d)); err != nil {
				return false
			}
		}
		return true
	}(); have {
		tracks, err = get(ctx, filepath.Dir(dir), a, b, progress)
		return tracks, nil, err
	}
	q := &quick{dir: dir, days: map[time.Time]*remote{}}
	if tracks, err = q.rough(ctx, k.box, a, b, progress); err != nil {
		if errors.Is(err, errNoHeats) { // then all of it
			tracks, err = get(ctx, filepath.Dir(dir), a, b, progress)
			return tracks, nil, err
		}
		return nil, nil, err
	}
	return tracks, func(ctx context.Context, who []uint32, progress func(float64)) ([]Track, error) {
		return q.exact(ctx, who, a, b, !world, progress)
	}, nil
}

func daysOf(a, b float64) (days []time.Time) {
	for d := unix(a).UTC().Truncate(24 * time.Hour); float64(d.Unix()) <= b; d = d.Add(24 * time.Hour) {
		days = append(days, d)
	}
	return days
}

type quick struct {
	dir  string
	mu   sync.Mutex
	days map[time.Time]*remote
}

// day is a day's archive, with what was found out about it before.
func (q *quick) day(ctx context.Context, d time.Time) (*remote, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r := q.days[d]; r != nil {
		return r, nil
	}
	var r *remote
	if raw, err := os.ReadFile(q.layoutFile(d)); err == nil {
		var m layout
		if json.Unmarshal(raw, &m) == nil && len(m.Parts) > 0 {
			r = newRemote(m.Parts)
			r.heats, r.folders = m.load()
			r.above = m.Above
		}
	}
	if r == nil {
		parts, err := assets(ctx, d)
		if err != nil {
			return nil, err
		}
		r = newRemote(parts)
	}
	q.days[d] = r
	return r, nil
}

func (q *quick) layoutFile(d time.Time) string {
	return filepath.Join(q.dir, d.Format(time.DateOnly)+".map")
}

// layout is where things are in an archive, as kept on disk.
type layout struct {
	Parts   []asset
	Heats   map[int][2]int64
	Folders []folderMark
	Above   []above
}

type folderMark struct {
	At   int64
	Name string
}

func (m layout) load() (map[int]span, []mark) {
	var heats map[int]span
	for n, h := range m.Heats {
		if heats == nil {
			heats = map[int]span{}
		}
		heats[n] = span{h[0], h[1]}
	}
	var folders []mark
	for _, f := range m.Folders {
		folders = append(folders, mark{f.At, f.Name})
	}
	return heats, folders
}

func (q *quick) save(d time.Time, r *remote) {
	m := layout{Parts: r.parts, Heats: map[int][2]int64{}, Above: r.above}
	for n, h := range r.heats {
		m.Heats[n] = [2]int64{h.at, h.size}
	}
	for _, f := range r.folders {
		m.Folders = append(m.Folders, folderMark{f.at, f.folder})
	}
	if raw, err := json.Marshal(m); err == nil {
		put(q.layoutFile(d), raw)
		keepNewest(q.dir, "*.map", notesKept)
	}
}

// put writes a file whole or not at all.
func put(name string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), "new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails once renamed
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

// rough gets where everyone was, from a to b.
func (q *quick) rough(ctx context.Context, box geo.Box, a, b float64, progress func(float64)) ([]Track, error) {
	type half struct {
		day  time.Time
		slot int
		file string
	}
	var halves, need []half
	var days []time.Time
	var total, done atomic.Int64
	all := &rough{box: box, from: a, to: b, seen: map[uint32][]seen{}, name: map[uint32]string{}}
	for n := int64(math.Floor(a / halfHour)); float64(n*halfHour) <= b; n++ {
		t := time.Unix(n*halfHour, 0).UTC()
		h := half{day: t.Truncate(24 * time.Hour)}
		h.slot = int(t.Sub(h.day) / (30 * time.Minute))
		h.file = filepath.Join(q.dir, fmt.Sprintf("%s %02d.heat", h.day.Format(time.DateOnly), h.slot))
		r, err := q.day(ctx, h.day)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", h.day.Format(time.DateOnly), err)
		}
		if err = r.findHeats(ctx); err != nil {
			return nil, err
		}
		if len(halves) == 0 || h.slot == 0 {
			days = append(days, h.day)
		}
		halves = append(halves, h)
		now := time.Now()
		if os.Chtimes(h.file, now, now) != nil { // the latest used are kept
			if _, ok := r.heats[h.slot]; !ok {
				return nil, errNoHeats
			}
			need = append(need, h)
			total.Add(r.heats[h.slot].size)
		}
	}
	// Locating aircraft folders and decoding the half hours both need
	// the archive layout, but neither needs the other's results. Altitude
	// corrections are applied only when we turn the observations into tracks.
	err := each(ctx, 2, func(ctx context.Context, job int) error {
		if job == 0 {
			for _, d := range days {
				r, err := q.day(ctx, d)
				if err != nil {
					return err
				}
				if r.folders == nil {
					if err := r.findFolders(ctx); err != nil {
						return err
					}
					q.save(d, r)
				}
				all.above = append(all.above, r.above...)
			}
			return nil
		}
		err := each(ctx, len(need), func(ctx context.Context, i int) error {
			r, err := q.day(ctx, need[i].day)
			if err != nil {
				return err
			}
			h := r.heats[need[i].slot]
			raw, err := r.read(ctx, h.at, h.size, func(n int) {
				if progress != nil {
					progress(float64(done.Add(int64(n))) / float64(total.Load()))
				}
			})
			if err != nil {
				return err
			}
			return put(need[i].file, raw)
		})
		if err != nil {
			return err
		}
		keepNewest(q.dir, "*.heat", heatsKept)
		for _, h := range halves {
			raw, err := os.ReadFile(h.file)
			if err == nil {
				err = all.add(raw, h.file+".region")
			}
			if err != nil {
				// Begin anew the next time, in case the archive was changed.
				os.Remove(h.file)
				os.Remove(q.layoutFile(h.day))
				return err
			}
		}
		if box != geo.World {
			keepNewest(q.dir, "*.heat.region", heatsKept)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	return all.tracks(), ctx.Err()
}

func (q *quick) exactFile(d time.Time) string {
	return filepath.Join(q.dir, d.Format(time.DateOnly)+".exact")
}

// exact gets the full tracks of some aircraft, from a to b.
func (q *quick) exact(ctx context.Context, who []uint32, a, b float64, bracket bool, progress func(float64)) ([]Track, error) {
	days := daysOf(a, b)
	var all []Track
	for i, d := range days {
		name := q.exactFile(d)
		have, _ := readDay(name)
		var need []uint32
		for _, hex := range who {
			if !slices.ContainsFunc(have, func(t Track) bool { return t.Hex == hex }) {
				need = append(need, hex)
			}
		}
		if len(need) > 0 {
			r, err := q.day(ctx, d)
			if err != nil {
				return nil, err
			}
			got, err := r.traces(ctx, need, func(f float64) {
				if progress != nil {
					progress((float64(i) + f) / float64(len(days)))
				}
			})
			if err != nil {
				return nil, err
			}
			have = append(have, got...)
			if err := writeDay(name, have); err != nil {
				return nil, err
			}
			keepNewest(q.dir, "*.exact", notesKept)
		}
		for _, t := range have {
			if slices.Contains(who, t.Hex) {
				all = append(all, t)
			}
		}
	}
	return cutTracks(all, a, b, bracket), nil
}

// traces reads the files of some aircraft. Any not there is left out.
func (r *remote) traces(ctx context.Context, who []uint32, progress func(float64)) ([]Track, error) {
	in := map[string][]uint32{}
	var names []string
	for _, hex := range who {
		f := fmt.Sprintf("%02x", hex&0xff)
		if in[f] == nil {
			names = append(names, f)
		}
		in[f] = append(in[f], hex)
	}
	var mu sync.Mutex
	var all []traced
	var done atomic.Int64
	err := each(ctx, len(names), func(ctx context.Context, i int) error {
		got, err := r.fromFolder(ctx, names[i], in[names[i]])
		mu.Lock()
		all = append(all, got...)
		mu.Unlock()
		progress(float64(done.Add(1)) / float64(len(names)))
		return err
	})
	if err != nil {
		return nil, err
	}
	return settle(all), nil
}

// fromFolder goes through one folder until it has what is asked for.
func (r *remote) fromFolder(ctx context.Context, name string, who []uint32) ([]traced, error) {
	from, to, err := r.folder(ctx, name)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, hex := range who {
		want[fmt.Sprintf("trace_full_%06x.json", hex)] = true
	}
	var out []traced
	const lot = 2 << 20
	var b []byte // from the place at on
	at := from
	entered := false
	for at < to && len(want) > 0 {
		e, ok := header(b, at)
		if !ok && len(b) < tarBlock || ok && int64(len(b)) < e.next()-at && want[filepath.Base(e.name)] {
			more, err := r.read(ctx, at+int64(len(b)), lot, nil)
			if err == io.EOF {
				break
			}
			if err != nil {
				return out, err
			}
			b = append(b, more...)
			continue
		}
		if !ok {
			return out, errors.New("flight archive: it is not laid out as expected")
		}
		if folder := e.folder(); folder != "" {
			if entered && folder != name {
				break
			}
			entered = folder == name
		}
		if base := filepath.Base(e.name); want[base] {
			delete(want, base)
			if t, ok := parseTrace(b[e.body()-at:e.body()-at+e.size], keep{box: geo.World}); ok {
				out = append(out, t)
			}
		}
		n := e.next() - at
		at = e.next()
		b = b[min(n, int64(len(b))):]
	}
	return out, nil
}
