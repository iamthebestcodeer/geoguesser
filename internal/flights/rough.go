package flights

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"os"
	"slices"
	"strings"
	"sync"

	"geoguesser/internal/geo"
)

const (
	heatEntry = 16         // bytes
	heatMark  = 0x0e7f7c9d // begins what is of the next ten seconds
	heatInfo  = 1 << 30    // latitudes from this on stand for a callsign

	usually = 2.5  // seconds into the ten that a position is from
	early   = 0.15 // and how much that says, against a second's error in the speeds
)

// seen is an aircraft's position at some moment of a stretch of time.
type seen struct {
	from, to float64 // unix seconds
	at       geo.LatLon
	alt, v   float64 // metres and metres per second
}

// rough collects tracks out of the archive's half-hour files, which have where
// every aircraft was in each ten seconds, but not when exactly.
type rough struct {
	box      geo.Box
	from, to float64
	seen     map[uint32][]seen
	name     map[uint32]string
	above    []above
}

// regionalHeat keeps the original record order and all time and callsign
// records, including names announced before an aircraft entered the box.
// The result can serve any interval within the same half hour.
func regionalHeat(b []byte, box geo.Box) []byte {
	var out []byte
	started := false
	for len(b) >= heatEntry {
		e := b[:heatEntry]
		b = b[heatEntry:]
		mark := binary.LittleEndian.Uint32(e) == heatMark
		started = started || mark
		if !started {
			continue
		}
		lat := int32(binary.LittleEndian.Uint32(e[4:]))
		if !mark && lat < heatInfo && !box.Contains(geo.LatLon{Lat: float64(lat) / 1e6, Lon: float64(int32(binary.LittleEndian.Uint32(e[8:]))) / 1e6}) {
			continue
		}
		out = append(out, e...)
	}
	return out
}

// A derived cache is disposable. Bind it to the compressed source and
// exact bounds, and verify it before changing the caller's track lists.
func heatRecords(raw []byte, box geo.Box, file string) ([]byte, error) {
	var key []byte
	if box != geo.World {
		key = append(key, "RGN1"...)
		for _, v := range []float64{box.South, box.West, box.North, box.East} {
			key = binary.LittleEndian.AppendUint64(key, math.Float64bits(v))
		}
		key = binary.LittleEndian.AppendUint32(key, crc32.ChecksumIEEE(raw))
		if cache, err := os.ReadFile(file); err == nil && len(cache) >= len(key)+4+heatEntry && bytes.HasPrefix(cache, key) {
			records := cache[len(key)+4:]
			if crc32.ChecksumIEEE(records) == binary.LittleEndian.Uint32(cache[len(key):]) {
				return records, nil
			}
		}
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	var buf bytes.Buffer
	// Gzip's final size is only an allocation hint. Read through EOF to
	// verify the checksum, including on the first request for a short clip.
	size := binary.LittleEndian.Uint32(raw[len(raw)-4:])
	if size <= 128<<20 {
		buf.Grow(int(size) + 512)
	}
	if _, err = buf.ReadFrom(z); err != nil {
		return nil, err
	}
	if box == geo.World {
		return buf.Bytes(), nil
	}
	records := regionalHeat(buf.Bytes(), box)
	if len(records) > 0 && len(records) < len(raw) {
		key = binary.LittleEndian.AppendUint32(key, crc32.ChecksumIEEE(records))
		_ = put(file, append(key, records...))
	}
	return records, nil
}

// add reads one half-hour file.
func (r *rough) add(raw []byte, file string) error {
	b, err := heatRecords(raw, r.box, file)
	if err != nil {
		return err
	}
	var mark [4]byte
	binary.LittleEndian.PutUint32(mark[:], heatMark)
	// First comes where each ten seconds begin, which the marks tell too.
	i := 0
	for i+heatEntry <= len(b) && !bytes.Equal(b[i:i+4], mark[:]) {
		i += heatEntry
	}
	if i+heatEntry > len(b) {
		return errors.New("flight archive: a file of positions without any")
	}
	var from, to float64
	for ; i+heatEntry <= len(b); i += heatEntry {
		e := b[i : i+heatEntry]
		word := func(k int) uint32 { return binary.LittleEndian.Uint32(e[k:]) }
		half := func(k int) int16 { return int16(binary.LittleEndian.Uint16(e[k:])) }
		if word(0) == heatMark {
			from = float64(uint64(word(4))<<32|uint64(word(8))) / 1000
			to = from + float64(half(12))/1000
			if from > r.to {
				break
			}
			continue
		}
		hex := word(0) & 0xffffff
		if lat := int32(word(4)); lat >= heatInfo {
			if s := strings.TrimSpace(strings.Trim(string(e[8:16]), "\x00")); s != "" {
				r.name[hex] = s
			}
			continue
		}
		at := geo.LatLon{Lat: float64(int32(word(4))) / 1e6, Lon: float64(int32(word(8))) / 1e6}
		alt := float64(half(12)) * 25 * feet
		if to < r.from || half(12) == -123 || half(14) < 0 || alt > maxAltitude || !r.box.Contains(at) {
			continue // on the ground, or of unknown speed, or too high
		}
		r.seen[hex] = append(r.seen[hex], seen{from, to, at, alt, float64(half(14)) / 10 * knots})
	}
	return nil
}

// tracks works out when each aircraft was where it was: its speed tells how long
// it took from one place to the next, which leaves little room in the ten seconds.
func (r *rough) tracks() []Track {
	who := make(chan uint32)
	var out []Track
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range archiveWorkers {
		wg.Go(func() {
			var own []Track
			for hex := range who {
				if t := r.track(hex); len(t.Points) >= 3 {
					own = append(own, t)
				}
			}
			mu.Lock()
			out = append(out, own...)
			mu.Unlock()
		})
	}
	for hex := range r.seen {
		who <- hex
	}
	close(who)
	wg.Wait()
	slices.SortFunc(out, func(a, b Track) int { return compare(float64(a.Hex), float64(b.Hex)) })
	return out
}

func (r *rough) track(hex uint32) Track {
	l := r.seen[hex]
	slices.SortStableFunc(l, func(a, b seen) int { return compare(a.from, b.from) })
	t := Track{Hex: hex, Meta: Meta{Callsign: r.name[hex], Category: kindBySpeed(l)}}
	for i := 0; i < len(l); {
		j := i + 1
		for j < len(l) && l[j].from-l[j-1].to <= 60 {
			j++
		}
		t.Points = append(t.Points, timed(l[i:j])...)
		i = j
	}
	if len(t.Points) > 0 {
		trueHeights(t.Points, r.above)
	}
	return t
}

// kindBySpeed is the category of what flies that fast: the files do not tell the type.
func kindBySpeed(l []seen) string {
	fast := 0.0
	for _, s := range l {
		fast = max(fast, s.v)
	}
	switch {
	case fast > 170:
		return "A3"
	case fast > 110:
		return fastCategory
	}
	return ""
}

// above is how far an aircraft was above the altitude that it went by, which
// assumes standard air.
type above struct {
	T, Lat, Lon float32 // T in seconds of the day
	Press, Off  float32 // metres
}

// heightsIn has some of the altitudes that one aircraft's file tells both ways.
func heightsIn(raw []byte) []above {
	t, ok := parseTrace(raw, keep{box: geo.World})
	if !ok || math.IsNaN(t.off) {
		return nil
	}
	// A few of each will do.
	var out []above
	for i := 0; i < len(t.both); i += len(t.both)/3 + 1 {
		out = append(out, t.both[i])
	}
	return out
}

// trueHeights corrects altitudes by what others in that part of the world at about
// that time had. The error grows with the altitude, as warm air does with it.
func trueHeights(l []Point, by []above) {
	if len(by) == 0 {
		return
	}
	mid := l[len(l)/2]
	at, t := geo.LatLon{Lat: mid.Lat, Lon: mid.Lon}, math.Mod(mid.T, 24*3600)
	const typical = 2000.0
	var n, x, y, xx, xy float64
	for _, a := range by {
		d := geo.Distance(at, geo.LatLon{Lat: float64(a.Lat), Lon: float64(a.Lon)}) / 300e3
		dt := (math.Mod(math.Abs(t-float64(a.T)), 24*3600)) / (3 * 3600)
		w := 1 / (1 + d*d) / (1 + d*d) / (1 + dt*dt)
		p, o := float64(a.Press)-typical, float64(a.Off)
		n, x, y, xx, xy = n+w, x+w*p, y+w*o, xx+w*p*p, xy+w*p*o
	}
	x, y = x/n, y/n
	slope := (xy/n - x*y) / (xx/n - x*x + 300*300)
	for i := range l {
		z := float64(l[i].Alt)
		l[i].Alt = float32(z + y + slope*(z-typical-x) - geo.SeaLevel(at))
	}
}

// timed works out the moments of positions in a row.
func timed(l []seen) []Point {
	n := len(l)
	if n < 2 {
		return nil
	}
	took := make([]float64, n) // since the one before
	for i := 1; i < n; i++ {
		took[i] = geo.Distance(l[i-1].at, l[i].at) / max(5, (l[i-1].v+l[i].v)/2)
	}
	at := make([]float64, n)
	for i := range at {
		at[i] = (l[i].from + l[i].to) / 2
	}
	for range 200 {
		moved := 0.0
		for i := range at {
			// What is kept is the first report of the ten seconds.
			sum, all := early*early*(l[i].from+usually), early*early
			if i > 0 {
				w := 1 / (0.4 + 0.03*took[i])
				sum, all = sum+w*w*(at[i-1]+took[i]), all+w*w
			}
			if i+1 < n {
				w := 1 / (0.4 + 0.03*took[i+1])
				sum, all = sum+w*w*(at[i+1]-took[i+1]), all+w*w
			}
			t := min(max(sum/all, l[i].from), l[i].to)
			moved = max(moved, math.Abs(t-at[i]))
			at[i] = t
		}
		if moved < 0.002 {
			break
		}
	}
	var out []Point
	for i, s := range l {
		a, b := max(0, i-1), min(n-1, i+1)
		x, y := geo.NewFrame(l[a].at).XY(l[b].at)
		d, dt := max(1, math.Hypot(x, y)), max(1, at[b]-at[a])
		out = append(out, Point{T: at[i], Lat: s.at.Lat, Lon: s.at.Lon, Alt: float32(s.alt),
			VE: float32(x / d * s.v), VN: float32(y / d * s.v), VU: float32((l[b].alt - l[a].alt) / dt)})
	}
	return out
}
