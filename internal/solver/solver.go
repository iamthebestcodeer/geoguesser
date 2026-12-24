// Package solver finds where a recording was made from the aircraft heard in it.
package solver

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

const (
	coarseGrid = 200.0  // metres between the spots tried first
	toneGrid   = 300.0  // and around jets, which are many and farther off
	toneCeil   = 3500.0 // metres above which a jet's whine is not looked for
	reach      = 7000.0 // how near an aircraft has to pass to be searched around
	audible    = 9000.0 // how near to be looked for once a spot is considered
	loud       = 1500.0 // so near that not hearing it speaks against a spot
	earMetres  = 1.5

	// Noise alone, tried at every pitch, scores 3 to 4. This is the least that
	// counts as recognizing a flight; a clip full of other tones needs more.
	leastDetect = 5.5
	maxMatches  = 6 // flights recognized at one spot

	perPath    = 12    // spots kept around each flight
	candidates = 60    // looked at closely for their clearest flight
	whining    = 30    // and for their clearest jet
	together   = 40    // and for all they hear
	apart      = 400.0 // metres between spots counted as different

	// Before is how much flight data is needed from before a clip: sound from
	// the farthest aircraft takes this many seconds to arrive.
	Before = 40.0
)

// Match is a flight recognized in the recording.
type Match struct {
	Hex   uint32
	Name  string
	Pitch float64 // Hz
	Score float64
}

// Guess is one possible spot.
type Guess struct {
	Spot  geo.LatLon
	Score float64
	// Clear is how far its matches stand above what the recording gives for
	// nothing, taken together. Many faint matches add to Score but not to this.
	Clear   float64
	Matches []Match
}

// Answer is the solver's best guess and the runners-up, best first. A straight
// flight sounds the same from both sides, so one flight alone often leaves two.
type Answer struct {
	Guess
	Others []Guess
	Took   time.Duration
	Tried  int
}

// Doubtful reports whether the answer is no better than chance would give: set
// against flights of the wrong hours, a room with a fan came to a Clear of 6, or
// to 16 with other spots close behind, before steady sounds were evened out, and
// to nothing since. The faintest answers placed right come to 7 to 10. Score does
// not tell them apart: six faint matches added up to 23.
func (a Answer) Doubtful() bool {
	return a.Clear < 8 || a.Clear < Weak && a.Tied()
}

// Weak is the Clear below which an answer may well be wrong.
const Weak = 15

// Tied reports whether another spot fits nearly as well.
func (a Answer) Tied() bool {
	return len(a.Others) > 0 && a.Others[0].Score > 0.85*a.Score
}

// ErrNothing means no flight could be made out.
var ErrNothing = errors.New("no aircraft in the flight data matches this recording")

// AirAt tells the air over a place at a unix time.
type AirAt func(at geo.LatLon, t float64) *sound.Air

type flight struct {
	track flights.Track
	path  *sound.Path
	air   *sound.Air
	tone  bool // to be looked for as a lone tone, not a hum
}

// sheets are the recording's ridges for each kind of sound.
type sheets struct{ hum, tone *sound.Ridges }

func (r sheets) of(f *flight) (*sound.Ridges, *sound.Band) {
	if f.tone {
		return r.tone, sound.Tone
	}
	return r.hum, sound.Hum
}

type spot struct {
	at    geo.LatLon
	score float32
}

type search struct {
	start   float64
	frames  int
	terrain *geo.Terrain
	flights []flight
	// The least score that counts as recognizing a hum and a tone.
	detectHum, detectTone float32
}

func (s *search) detect(f *flight) float32 {
	if f.tone {
		return s.detectTone
	}
	return s.detectHum
}

// buffers are one worker's scratch space.
type buffers struct {
	heard  []sound.Heard
	weight []float32
	acc    []float32
}

// Solve searches the whole region. tracks must cover the clip and Before
// seconds ahead of it. progress is called with 0 to 1 from many goroutines.
func Solve(ctx context.Context, clip sound.Clip, tracks []flights.Track, terrain *geo.Terrain, air AirAt, progress func(float64)) (Answer, error) {
	began := time.Now()
	spec := sound.Analyze(clip)
	s := &search{
		start: spec.Start, frames: len(spec.Frames), terrain: terrain,
	}
	if s.frames == 0 {
		return Answer{}, errors.New("the recording is too short")
	}
	for _, t := range tracks {
		for _, p := range sound.Paths(t.Points) {
			s.flights = append(s.flights, newFlight(t, p, clip, air))
		}
	}
	// Hums first, tones after.
	slices.SortStableFunc(s.flights, func(a, b flight) int {
		switch {
		case a.tone == b.tone:
			return 0
		case b.tone:
			return -1
		}
		return 1
	})
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}

	// First every spot on a coarse grid around each flight, with lines widened
	// to forgive the spacing.
	type job struct {
		f    *flight
		x, y float64
	}
	var jobs []job
	for i := range s.flights {
		f := &s.flights[i]
		s.grid(f, func(x, y float64) { jobs = append(jobs, job{f, x, y}) })
	}
	coarse := sheets{spec.Ridge(sound.Hum, 4).Thin(), spec.Ridge(sound.Tone, 4).Thin()}
	scores := make([]float32, len(jobs))
	var done atomic.Int64
	sound.Parallel(len(jobs), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		j := jobs[i]
		at := j.f.path.Frame.LatLon(j.x, j.y)
		scores[i], _, _ = s.match(coarse, j.f, at, &bufs[w])
		if n := done.Add(1); n%512 == 0 && progress != nil {
			progress(0.8 * float64(n) / float64(len(jobs)))
		}
	})
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	// Nearly every spot tried is wrong, so what most of them reach is what
	// this clip gives for nothing.
	usual := func(tone bool) float32 {
		var all []float32
		for i, v := range scores {
			if jobs[i].f.tone == tone {
				all = append(all, v)
			}
		}
		slices.Sort(all)
		if len(all) == 0 {
			return leastDetect
		}
		return max(leastDetect, all[len(all)*9/10])
	}
	s.detectHum, s.detectTone = usual(false), usual(true)
	var best []spot
	numHums := 0 // which come first
	for i := 0; i < len(jobs); {
		var near []spot
		f := jobs[i].f
		for ; i < len(jobs) && jobs[i].f == f; i++ {
			if scores[i] > s.detect(f) {
				near = append(near, spot{f.path.Frame.LatLon(jobs[i].x, jobs[i].y), scores[i]})
			}
		}
		best = append(best, distinct(near, perPath)...)
		if !f.tone {
			numHums = len(best)
		}
	}
	if len(best) == 0 {
		return Answer{Took: time.Since(began), Tried: len(jobs)}, ErrNothing
	}
	// Several flights that each fit fairly well say more than one that fits
	// better, so spots are also picked by all their flights.
	sums := slices.Clone(best)
	sound.Parallel(len(sums), func(w, i int) {
		sums[i].score = 0
		for k := range s.flights {
			f := &s.flights[k]
			if v, _, _ := s.match(coarse, f, sums[i].at, &bufs[w]); v > s.detect(f) {
				sums[i].score += v - s.detect(f)/2
			}
		}
	})
	// Hums and tones are picked apart, or the many jets would crowd out the rest.
	hums, tones := slices.Clone(best[:numHums]), slices.Clone(best[numHums:])
	best = distinct(hums, candidates)
	for _, more := range [][]spot{distinct(tones, whining), distinct(sums, together)} {
		for _, c := range more {
			if !slices.ContainsFunc(best, func(o spot) bool { return o.at == c.at }) {
				best = append(best, c)
			}
		}
	}

	// Then the promising ones closely, against every flight at once.
	fine := sheets{spec.Ridge(sound.Hum, 0), spec.Ridge(sound.Tone, 0)}
	guesses := make([]Guess, len(best))
	done.Store(0)
	sound.Parallel(len(best), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		guesses[i] = s.refine(fine, best[i].at, &bufs[w])
		if progress != nil {
			progress(0.8 + 0.2*float64(done.Add(1))/float64(len(best)))
		}
	})
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	slices.SortFunc(guesses, func(a, b Guess) int { return cmp(b.Score, a.Score) })
	var kept []Guess
	for _, g := range guesses {
		if len(g.Matches) > 0 && !slices.ContainsFunc(kept, func(k Guess) bool { return geo.Distance(k.Spot, g.Spot) < apart }) {
			kept = append(kept, g)
		}
	}
	a := Answer{Took: time.Since(began), Tried: len(jobs)}
	if len(kept) == 0 {
		return a, ErrNothing
	}
	a.Guess, a.Others = kept[0], kept[1:min(len(kept), 5)]
	return a, nil
}

func newFlight(t flights.Track, p *sound.Path, clip sound.Clip, air AirAt) flight {
	mid := min(max(clip.Start+clip.Duration()/2, p.Start), p.End())
	pos, _ := p.At(mid)
	return flight{t, p, air(p.Frame.LatLon(pos.X, pos.Y), mid), !t.Meta.Kind().Tonal()}
}

func cmp(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// distinct keeps the best spots that are apart from each other.
func distinct(in []spot, n int) []spot {
	slices.SortFunc(in, func(a, b spot) int { return cmp(float64(b.score), float64(a.score)) })
	var out []spot
	for _, c := range in {
		if len(out) == n {
			break
		}
		if !slices.ContainsFunc(out, func(o spot) bool { return geo.Distance(o.at, c.at) < apart }) {
			out = append(out, c)
		}
	}
	return out
}

// grid calls fn with the spots in earshot of the path during the clip.
func (s *search) grid(f *flight, fn func(x, y float64)) {
	p, grid, ceil := f.path, coarseGrid, math.Inf(1)
	if f.tone {
		grid, ceil = toneGrid, toneCeil
	}
	from, to := max(p.Start, s.start-Before/2), min(p.End(), s.start+float64(s.frames)*sound.FrameHop)
	if to-from < 10 {
		return
	}
	seen := map[[2]int]bool{}
	r := int(reach / grid)
	for t := from; t <= to; t += 2 {
		pos, _ := p.At(t)
		if pos.Z > ceil {
			continue
		}
		cx, cy := int(math.Round(pos.X/grid)), int(math.Round(pos.Y/grid))
		for dy := -r; dy <= r; dy++ {
			for dx := -r; dx <= r; dx++ {
				c := [2]int{cx + dx, cy + dy}
				if dx*dx+dy*dy > r*r || seen[c] {
					continue
				}
				seen[c] = true
				x, y := float64(c[0])*grid, float64(c[1])*grid
				if geo.Region.Contains(p.Frame.LatLon(x, y)) {
					fn(x, y)
				}
			}
		}
	}
}

// hear fills the buffers with what the spot hears of the flight, and returns
// how near it came. ok is false if it was out of earshot.
func (s *search) hear(r sheets, f *flight, at geo.LatLon, b *buffers) (near float64, ok bool) {
	return s.hearFrames(r.hum.Hop, len(r.hum.Frames), f, at, b)
}

func (s *search) hearFrames(hop float64, n int, f *flight, at geo.LatLon, b *buffers) (near float64, ok bool) {
	b.heard, b.weight = b.heard[:n], b.weight[:n]
	clear(b.weight)
	x, y := f.path.Frame.XY(at)
	// Of a long recording, only the while the aircraft was around.
	const every = 10.0
	from, to := n, 0
	first := max(0, int((f.path.Start-s.start)/every)-1) * int(every/hop)
	last := min(float64(n), (f.path.End()-s.start+Before)/hop+1)
	for i := first; float64(i) < last; i += int(every / hop) {
		pos, _ := f.path.At(s.start + float64(i)*hop)
		if math.Hypot(pos.X-x, pos.Y-y) < 1.6*audible+every*200 {
			from, to = min(from, i), i+int(every/hop)
		}
	}
	to = min(to, n)
	if from >= to {
		return math.Inf(1), false
	}
	heard := b.heard[from:to]
	ear := sound.Vec{X: x, Y: y, Z: s.terrain.Elevation(at) + earMetres}
	if hop > sound.FrameHop {
		// On the coarse ridges, every other frame halfway between its neighbours
		// is as good, and takes half as long.
		half := heard[:(len(heard)+1)/2]
		f.path.Hear(ear, s.start+float64(from)*hop, 2*hop, f.air, half)
		for i := len(heard) - 1; i >= 0; i-- {
			a := half[i/2]
			if b := i/2 + 1; i%2 == 1 && b < len(half) {
				a.Shift, a.Distance, a.OK = (a.Shift+half[b].Shift)/2, (a.Distance+half[b].Distance)/2, a.OK && half[b].OK
			}
			heard[i] = a
		}
	} else {
		f.path.Hear(ear, s.start+float64(from)*hop, hop, f.air, heard)
	}
	near = math.Inf(1)
	for _, h := range heard {
		if h.OK {
			near = min(near, h.Distance)
		}
	}
	if near > audible {
		return near, false
	}
	seconds := 0.0
	for i, h := range heard {
		if h.OK && h.Distance < 1.6*audible {
			b.weight[from+i] = float32(near / h.Distance)
			seconds += hop
		}
	}
	return near, seconds >= 10
}

func (s *search) match(r sheets, f *flight, at geo.LatLon, b *buffers) (score float32, pitch int, near float64) {
	near, ok := s.hear(r, f, at, b)
	if !ok {
		return 0, 0, near
	}
	sheet, _ := r.of(f)
	score, pitch = sheet.Match(b.heard, b.weight, b.acc)
	return score, pitch, near
}

type found struct {
	f     *flight
	score float32
	pitch int
}

// judge scores a spot against every flight in earshot. The clearest is taken
// out of the picture before the next is looked for, so that two flights cannot
// both be recognized in one line.
func (s *search) judge(r sheets, at geo.LatLon, b *buffers) (float64, []found) {
	var left []*flight
	for i := range s.flights {
		f := &s.flights[i]
		if _, ok := s.hear(r, f, at, b); ok {
			left = append(left, f)
		}
	}
	var out []found
	total := 0.0
	own := false
	for len(left) > 0 && len(out) < maxMatches {
		var top found
		k := -1
		for i, f := range left {
			if v, p, _ := s.match(r, f, at, b); k < 0 || v-s.detect(f) > top.score-s.detect(top.f) {
				top, k = found{f, v, p}, i
			}
		}
		if k < 0 || top.score < s.detect(top.f) {
			break
		}
		total += float64(top.score - s.detect(top.f)/2)
		out = append(out, top)
		left = slices.Delete(left, k, k+1)
		if !own {
			r, own = sheets{r.hum.Clone(), r.tone.Clone()}, true
		}
		s.hear(r, top.f, at, b)
		_, band := r.of(top.f)
		r.hum.Erase(b.heard, b.weight, band.Hz(top.pitch), band)
		r.tone.Erase(b.heard, b.weight, band.Hz(top.pitch), band)
	}
	for _, f := range left {
		if f.tone {
			continue // many jets only roar
		}
		if v, _, near := s.match(r, f, at, b); near < loud {
			total -= float64(s.detect(f)-v) / 2
		}
	}
	return total, out
}

func (s *search) refine(r sheets, at geo.LatLon, b *buffers) Guess {
	_, in := s.judge(r, at, b)
	if len(in) == 0 {
		// Too far off to recognize any on the sharp lines: start from the
		// flight that comes closest.
		var top found
		for i := range s.flights {
			f := &s.flights[i]
			if v, p, _ := s.match(r, f, at, b); v > top.score {
				top = found{f, v, p}
			}
		}
		if top.f == nil {
			return Guess{Spot: at}
		}
		in = []found{top}
	}
	at = s.climb(r, at, in[:1], []float64{100, 50, 25}, b)
	// Placed by its main flight, the spot shows which others are there too.
	total, all := s.judge(r, at, b)
	if len(all) > 1 {
		at = s.climb(r, at, all, []float64{100, 50, 25, 10}, b)
		total, all = s.judge(r, at, b)
	}
	g := Guess{Spot: at, Score: total}
	for _, m := range all {
		_, band := r.of(m.f)
		g.Clear += float64(m.score - s.detect(m.f))
		g.Matches = append(g.Matches, Match{m.f.track.Hex, m.f.track.Name(), band.Hz(m.pitch), float64(m.score)})
	}
	return g
}

// climb moves the spot to where the flights fit best.
func (s *search) climb(r sheets, at geo.LatLon, in []found, steps []float64, b *buffers) geo.LatLon {
	sum := func(p geo.LatLon) (v float32) {
		for _, m := range in {
			x, _, _ := s.match(r, m.f, p, b)
			v += x
		}
		return v
	}
	best := sum(at)
	for _, step := range steps {
		for range 6 {
			fr := geo.NewFrame(at)
			moved := false
			for dy := -2.0; dy <= 2; dy++ {
				for dx := -2.0; dx <= 2; dx++ {
					p := fr.LatLon(dx*step, dy*step)
					if v := sum(p); v > best {
						best, at, moved = v, p, true
					}
				}
			}
			if !moved {
				break
			}
		}
	}
	return at
}
