// Package solver finds where a recording was made from the aircraft heard in it.
package solver

import (
	"context"
	"errors"
	"math"
	"math/bits"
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
	minClear    = 8.0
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
	Near  float64 // metres it passed away
}

// Guess is one possible spot.
type Guess struct {
	Interpolated bool // aircraft positions inferred across a gap covering the recording
	Spot         geo.LatLon
	Score        float64
	// Clear is how far its matches stand above what the recording gives for
	// nothing, taken together, without the bonus for a detection.
	Clear   float64
	Matches []Match
	// Clock is how much later than stated the recording was made, in seconds.
	Clock float64
	// usual is what a hum and a tone had to reach to be recognized.
	usual     [2]float32
	sustained float64 // support throughout a short single-aircraft recording
}

// Flights is how many aircraft it recognized. One lost for a while is matched in
// parts.
func (g Guess) Flights() int {
	seen := map[uint32]bool{}
	for _, m := range g.Matches {
		seen[m.Hex] = true
	}
	return len(seen)
}

// Answer is the solver's best guess and the runners-up, best first. A straight
// flight sounds the same from both sides, so one flight alone often leaves two.
type Answer struct {
	Guess
	Others []Guess
	Took   time.Duration
	Tried  int
	// Slack is how far off the recording's time was allowed to be, in seconds.
	Slack float64
	// all are the guesses, Others and more, for Sharpen to choose from.
	all []Guess
}

// Doubtful reports whether the answer is no better than chance would give: set
// against flights of the wrong hours, a room with a fan came to a Clear of 6, or
// to 16 with other spots close behind, before steady sounds were evened out, and
// to nothing since. The faintest answers placed right come to 7 to 10. Score also
// includes a bonus for detections and penalties for missing nearby flights.
func (a Answer) Doubtful() bool { return a.Clear < minClear || a.Clear < Weak && a.Tied() }

// ByStatedTime reports whether the spot holds only if the time stated does: one
// flight does not tell where along its path the spot lies.
func (a Answer) ByStatedTime() bool { return a.Slack > Sure && a.Flights() == 1 && a.Clock == 0 }

// Weak is the Clear below which an answer may well be wrong.
const Weak = 18

const rivalFraction = 0.85

// Rivals are the other spots that fit nearly as well, best first.
func (a Answer) Rivals() []Guess {
	n := 0
	for n < len(a.Others) && a.Others[n].Score > rivalFraction*a.Score {
		n++
	}
	return a.Others[:n]
}

// Tied reports whether another spot fits nearly as well.
func (a Answer) Tied() bool { return len(a.Rivals()) > 0 }

// ErrNothing means no flight could be made out.
var ErrNothing = errors.New("no aircraft in the flight data matches this recording")

// AirAt tells the air over a place at a unix time.
type AirAt func(at geo.LatLon, t float64) *sound.Air

type flight struct {
	full   func() *sound.Path // lazy refinement for wide searches
	track  flights.Track
	path   *sound.Path
	air    *sound.Air
	tone   bool // to be looked for as a lone tone, not a hum
	either bool // whether it is looked for as the other too
}

// Recording shares immutable measurements between the wide search, grid
// search and track refinements of one solve. Use its methods sequentially.
type Recording struct {
	// TurnAir optionally supplies local winds for the winning regional jet.
	TurnAir      func(context.Context, geo.LatLon, float64) *sound.Air
	spec         *sound.Spectrogram
	Clip         sound.Clip
	fine, coarse sheets
}

func (rec *Recording) measure() {
	if rec.fine.hum == nil {
		rec.Prepare()
	}
}

// Prepare measures the clip before solving so the desktop can also display
// its spectrogram and fit curves. The returned measurements are read-only.
func (rec *Recording) Prepare() (*sound.Spectrogram, *sound.Ridges, *sound.Ridges) {
	spec := sound.Analyze(rec.Clip)
	rec.spec = nil
	if rec.Clip.Duration() <= 2*passReach {
		rec.spec = spec
	}
	rec.fine.hum, rec.coarse.hum = spec.RidgePair(sound.Hum, 4)
	rec.fine.tone, rec.coarse.tone = spec.RidgePair(sound.Tone, 4)
	return spec, rec.fine.hum, rec.fine.tone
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
	clock float64
	score float32
	by    []uint32 // the aircraft that speak for it, where known
	main  [2]uint32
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

// Solve searches the whole region for where a clip was recorded, at the time it
// says or up to slack seconds from that. tracks must cover the clip and Before
// seconds ahead of it, and slack each way. progress is called with 0 to 1 from many
// goroutines.
//
// It searches twice: from the flights, which places a single one too, and from the
// sound as SolveWide does, for at a wrong time no spot fits several aircraft. With
// more slack than Sure, the first goes by the time stated, and is left out where a
// long clip's aircraft settle time and place between them.
func Solve(ctx context.Context, clip sound.Clip, slack float64, tracks []flights.Track, terrain *geo.Terrain, air AirAt, progress func(float64)) (Answer, error) {
	return (&Recording{Clip: clip}).SolveRough(ctx, slack, tracks, nil, terrain, air, progress)
}

// TrackLookup replaces the requested rough flights. It returns the merged
// traffic and the confirmed subset, or nil slices when unavailable.
type TrackLookup func(ids []uint32) (merged, confirmed []flights.Track, err error)

// SolveRough uses a regional shortlist to fetch detailed tracks. Pass nil
// when all tracks are already exact.
func (rec *Recording) SolveRough(ctx context.Context, slack float64, tracks []flights.Track, fetch TrackLookup, terrain *geo.Terrain, air AirAt, progress func(float64)) (Answer, error) {
	clip := rec.Clip
	began := time.Now()
	if progress == nil {
		progress = func(float64) {}
	}
	slack = max(slack, unsure)
	screened := 0
	var cached screen
	confirmed := tracks
	if fetch != nil {
		confirmed = nil
		// When time is known, screen aircraft before choosing any locations.
		// A coarse track can put the best local peak on the wrong side of a
		// pass. Re-climbing from that spot alone may never find the other peak.
		if slack <= Sure && clip.Duration() <= 2*passReach {
			var ids []uint32
			ids, screened, cached = rec.roughCandidates(ctx, tracks, terrain, air)
			if ctx.Err() != nil {
				return Answer{}, ctx.Err()
			}
			if len(ids) > 0 {
				merged, exact, err := fetch(ids)
				if err != nil {
					return Answer{}, err
				}
				if len(merged) > 0 {
					tracks, confirmed = merged, exact
				}
				fetch = nil
			}
		}
	}
	// With a wider clock search or longer clip, use the guesses themselves
	// to identify the flights worth fetching, as in the worldwide search.
	var refined []flights.Track
	sharpen := func(a Answer) (Answer, error) {
		merged, _, err := fetch(a.Heard())
		if err != nil || len(merged) == 0 {
			return a, err
		}
		refined = merged
		return rec.Sharpen(ctx, a, merged, terrain, air, func(float64) {})
	}
	share := 0.2
	if slack > Sure {
		share = 0.6
	}
	var turn *flight
	a, err := rec.SolveWide(ctx, slack, tracks, geo.Region, terrain, air, air, func(f float64) { progress(share * f) })
	if err == nil && fetch != nil {
		a, err = sharpen(a)
	} else if errors.Is(err, ErrNothing) && slack > Sure && slack <= stated && clip.Duration() <= 2*passReach {
		a, turn, err = rec.turningJet(ctx, slack, tracks, fetch, terrain, air, a)
	}
	if err != nil && !errors.Is(err, ErrNothing) {
		return a, err
	}
	if slack > Sure && (slack > stated || err == nil && clip.Duration() > short && a.Flights() > 1 && !a.Tied()) {
		return a, err
	}
	b, err := rec.byGrid(ctx, slack, tracks, cached, fetch != nil || len(confirmed) == 0, terrain, air, func(f float64) { progress(share + (1-share)*f) })
	if err == nil && fetch != nil {
		b, err = sharpen(b)
	}
	if err != nil && !errors.Is(err, ErrNothing) {
		return b, err
	}
	all := slices.Clone(b.all)
	for _, g := range a.all {
		// One straight flight fits as well at any clock, so the one stated is as
		// good as what the search came upon.
		if len(g.Matches) > 0 && g.Flights() == 1 && slack > Sure && slices.ContainsFunc(all, func(o Guess) bool {
			return o.Clock == 0 && len(o.Matches) > 0 && o.Matches[0].Hex == g.Matches[0].Hex && o.Score > rivalFraction*g.Score
		}) {
			continue
		}
		all = append(all, g)
	}
	out, err := conclude(all, Answer{Took: time.Since(began), Tried: screened + a.Tried + b.Tried, Slack: slack})
	if err != nil {
		return out, err
	}
	if turn != nil && math.Abs(out.Clock-a.Clock) <= 2 && geo.Distance(a.Spot, out.Spot) < apart {
		out, err = rec.refineTurn(ctx, out, *turn, terrain, air)
		if err != nil {
			return out, err
		}
	}
	out, err = out.comparePasses()
	if err == nil {
		if refined != nil {
			tracks = refined
		}
		out = rec.clockFits(out, tracks, terrain, air)
		out = rec.passAlternatives(out, tracks, terrain, air)
		if len(confirmed) > 0 {
			out = rec.gapAlternatives(ctx, out, confirmed, terrain, air)
		}
		out = rec.driftAlternative(out, tracks, terrain, air)
		out = rec.partialAlternatives(out, tracks, terrain, air)
		out.Took = time.Since(began)
	}
	return out, err
}

// byGrid tries a grid of spots around every flight.
func (rec *Recording) byGrid(ctx context.Context, slack float64, tracks []flights.Track, cached screen, rough bool, terrain *geo.Terrain, air AirAt, progress func(float64)) (Answer, error) {
	clip := rec.Clip
	began := time.Now()
	rec.measure()
	s := &search{
		start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain,
		detectHum: leastDetect, detectTone: leastDetect,
	}
	if s.frames == 0 {
		return Answer{}, errors.New("the recording is too short")
	}
	for _, t := range tracks {
		for _, p := range sound.Paths(t.Points) {
			s.fly(t, p, clip, air)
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
	coarse := rec.coarse
	best, tried := s.scan(ctx, coarse, bufs, cached, func(f float64) { progress(0.8 * f) })
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	if len(best) == 0 {
		return Answer{Took: time.Since(began), Tried: tried}, ErrNothing
	}
	var hums, tones, all []spot
	for _, l := range best {
		if all = append(all, l.spot); l.f.tone {
			tones = append(tones, l.spot)
		} else {
			hums = append(hums, l.spot)
		}
	}
	// Several flights that each fit fairly well say more than one that fits
	// better, so spots are also picked by all their flights.
	sound.Parallel(len(all), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		all[i].score = 0
		for k := range s.flights {
			f := &s.flights[k]
			if v, _, _ := s.match(coarse, f, all[i].at, &bufs[w]); v > s.detect(f) {
				all[i].score += v - s.detect(f)/2
			}
		}
	})
	// Hums and tones are picked apart, or the many jets would crowd out the rest.
	picked := distinct(hums, candidates)
	for _, more := range [][]spot{distinct(tones, whining), distinct(all, together)} {
		for _, c := range more {
			if !slices.ContainsFunc(picked, func(o spot) bool { return o.at == c.at }) {
				picked = append(picked, c)
			}
		}
	}

	// Then the promising ones closely, against every flight at once.
	fine := rec.fine
	// A coarse match can vanish on sharp ridges. Check every lead before
	// climbing. With rough tracks a weak lead can become strong after
	// sharpening, so retain the whole set. Likewise for long recordings
	// which may be placed by several individually faint aircraft.
	var leads []found
	var threshold float32
	if !rough && float64(s.frames)*sound.FrameHop <= 2*passReach && len(picked) > timed {
		leads = make([]found, len(picked))
		ranked := make([]float32, len(picked))
		sound.Parallel(len(picked), func(w, i int) {
			if ctx.Err() != nil {
				return
			}
			leads[i] = s.leadAt(fine, picked[i].at, &bufs[w])
			ranked[i] = leads[i].score
		})
		slices.Sort(ranked)
		// Keep at least as many as can get clock refinement, plus every
		// match with at least half the leading amplitude.
		threshold = min(ranked[len(ranked)-timed], ranked[len(ranked)-1]/2)
	}
	guesses := make([]Guess, len(picked))
	var done atomic.Int64
	sound.Parallel(len(picked), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		if leads == nil {
			guesses[i] = s.refine(fine, picked[i].at, &bufs[w])
		} else if leads[i].score >= threshold {
			guesses[i] = s.refineLead(fine, picked[i].at, leads[i], &bufs[w])
		}
		progress(0.8 + 0.2*float64(done.Add(1))/float64(len(picked)))
	})
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	if slack > 0 {
		slices.SortFunc(guesses, func(a, b Guess) int { return cmp(b.Score, a.Score) })
		sound.Parallel(min(len(guesses), timed), func(w, i int) {
			// One flight alone fits as well at any clock, somewhere along its path.
			if ctx.Err() == nil && guesses[i].Flights() > 1 {
				guesses[i] = s.time(fine, guesses[i], slack, &bufs[w])
			}
		})
	}
	return s.finish(guesses, Answer{Took: time.Since(began), Tried: tried, Slack: slack}, fine, air, &bufs[0])
}

// conclude fills in the answer: the best guess, and others elsewhere.
func conclude(guesses []Guess, a Answer) (Answer, error) {
	slices.SortFunc(guesses, func(a, b Guess) int { return cmp(b.Score, a.Score) })
	var kept []Guess
	for _, g := range guesses {
		if len(g.Matches) > 0 && !slices.ContainsFunc(kept, func(k Guess) bool { return geo.Distance(k.Spot, g.Spot) < apart }) {
			kept = append(kept, g)
		}
	}
	if len(kept) == 0 {
		return a, ErrNothing
	}
	a.Guess, a.Others, a.all = kept[0], kept[1:min(len(kept), 5)], kept
	return a, nil
}

// at is the search with the recording made that much later.
func (s *search) at(clock float64) *search {
	c := *s
	c.start += clock
	return &c
}

// lead is a spot where one flight fits.
type lead struct {
	f *flight
	spot
}

// scan samples a grid around each flight and returns the best
// of each and how many it tried. It also sets what counts as recognizing one.
func (s *search) scan(ctx context.Context, r sheets, bufs []buffers, cached screen, progress func(float64)) ([]lead, int) {
	type job struct {
		f    *flight
		x, y float64
	}
	var jobs []job
	for i := range s.flights {
		f := &s.flights[i]
		s.grid(f, func(x, y float64) { jobs = append(jobs, job{f, x, y}) })
	}
	scores := make([]float32, len(jobs))
	// Measure the background on a uniform lattice. Fill in nearby
	// positions around good fits before selecting any local maxima.
	type key struct {
		f    *flight
		x, y int
	}
	var initial, follow []int
	coarse := map[key]int{}
	index := func(j job) key {
		grid := coarseGrid
		if j.f.tone {
			grid = toneGrid
		}
		return key{j.f, int(j.x / grid), int(j.y / grid)}
	}
	var current *flight
	var saved []float32
	var pending []int
	for i, j := range jobs {
		k := index(j)
		if k.x%2 == 0 && k.y%2 == 0 {
			if current != j.f {
				current = j.f
				saved = cached.scores(current)
			}
			if len(saved) > 0 {
				scores[i], saved = saved[0], saved[1:]
			} else {
				pending = append(pending, i)
			}
			initial = append(initial, i)
			coarse[k] = i
		}
	}
	run := func(ids []int, start float64) {
		const batch = 32
		var done atomic.Int64
		sound.Parallel((len(ids)+batch-1)/batch, func(w, n int) {
			if ctx.Err() != nil {
				return
			}
			for _, i := range ids[n*batch : min(len(ids), (n+1)*batch)] {
				j := jobs[i]
				scores[i], _, _ = s.match(r, j.f, j.f.path.Frame.LatLon(j.x, j.y), &bufs[w])
			}
			if n := done.Add(batch); n%512 == 0 {
				progress(start + 0.5*float64(n)/float64(max(len(ids), int(n))))
			}
		})
	}
	run(pending, 0)
	if ctx.Err() != nil {
		return nil, 0
	}
	progress(0.5)
	usual := func(tone bool) float32 {
		var all []float32
		for _, i := range initial {
			if jobs[i].f.tone == tone {
				all = append(all, scores[i])
			}
		}
		if len(all) == 0 {
			return leastDetect
		}
		slices.Sort(all)
		return max(leastDetect, all[len(all)*9/10])
	}
	s.detectHum, s.detectTone = usual(false), usual(true)
	for i, j := range jobs {
		k := index(j)
		if k.x%2 == 0 && k.y%2 == 0 {
			continue
		}
		best := float32(-1)
		for x := k.x &^ 1; x <= k.x+1; x += 2 {
			for y := k.y &^ 1; y <= k.y+1; y += 2 {
				if id, ok := coarse[key{j.f, x, y}]; ok {
					best = max(best, scores[id])
				}
			}
		}
		// Include isolated boundary cells and allow a noise standard deviation
		// for a signal falling between samples.
		if best < 0 || best >= s.detect(j.f)-1 {
			follow = append(follow, i)
		}
	}
	run(follow, 0.5)
	progress(1)
	var out []lead
	for i := 0; i < len(jobs); {
		var near []spot
		f := jobs[i].f
		for ; i < len(jobs) && jobs[i].f == f; i++ {
			if scores[i] > s.detect(f) {
				near = append(near, spot{at: f.path.Frame.LatLon(jobs[i].x, jobs[i].y), score: scores[i]})
			}
		}
		for _, o := range distinct(near, perPath) {
			out = append(out, lead{f, o})
		}
	}
	return out, len(pending) + len(follow)
}

// fly adds a stretch of a flight to those looked for, as the kinds of sound that it
// may have made.
func (s *search) fly(t flights.Track, p *sound.Path, clip sound.Clip, air AirAt) {
	f := newFlight(t, p, clip, air)
	f.either = t.Meta.Kind() == flights.Fast
	s.flights = append(s.flights, f)
	if f.either {
		f.tone = !f.tone
		s.flights = append(s.flights, f)
	}
}

// twins tells whether two are one flight, looked for as two kinds of sound.
func twins(a, b *flight) bool {
	return a.either && b.either && a.tone != b.tone && a.track.Hex == b.track.Hex && a.path.Start == b.path.Start
}

func newFlight(t flights.Track, p *sound.Path, clip sound.Clip, air AirAt) flight {
	if air == nil {
		return flight{track: t, path: p, tone: !t.Meta.Kind().Tonal()}
	}
	mid := min(max(clip.Start+clip.Duration()/2, p.Start), p.End())
	pos, _ := p.At(mid)
	return flight{track: t, path: p, air: air(p.Frame.LatLon(pos.X, pos.Y), mid), tone: !t.Meta.Kind().Tonal()}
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
		if !slices.ContainsFunc(out, func(o spot) bool { return math.Abs(o.clock-c.clock) < 4 && geo.Distance(o.at, c.at) < apart }) {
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
	seen := map[[2]int]uint64{}
	r := int(reach / grid)
	for t := from; t <= to; t += 2 {
		pos, _ := p.At(t)
		if pos.Z > ceil {
			continue
		}
		cx, cy := int(math.Round(pos.X/grid)), int(math.Round(pos.Y/grid))
		for dy := -r; dy <= r; dy++ {
			// Consecutive discs overlap almost entirely. Mark a row in
			// blocks of 64 cells, visiting only new bits from west to east.
			half := int(math.Sqrt(float64(r*r - dy*dy)))
			lo, hi := cx-half, cx+half
			for x0 := lo &^ 63; x0 <= hi; x0 += 64 {
				key := [2]int{x0, cy + dy}
				mask := (^uint64(0) << max(0, lo-x0)) & (^uint64(0) >> max(0, x0+63-hi))
				prev := seen[key]
				if mask&^prev == 0 {
					continue
				}
				seen[key] = prev | mask
				for cells := mask &^ prev; cells != 0; cells &= cells - 1 {
					x, y := float64(x0+bits.TrailingZeros64(cells))*grid, float64(cy+dy)*grid
					if geo.Region.Contains(p.Frame.LatLon(x, y)) {
						fn(x, y)
					}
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
			// Free-field pressure falls as 1/r, intensity as 1/r². Average the two
			// relative weights to favor the closest part of the pass
			// while retaining the pitch on approach and departure.
			w := float32(near / h.Distance)
			b.weight[from+i] = w * (1 + w) / 2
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
	near  float64
}

// matchScore gives the first flight its usual score. A further flight just
// clearing detection should not suddenly add half the threshold to a spot.
// Let that bonus grow with the evidence above the threshold until the
// flight scores as much as it would on its own.
func matchScore(score, threshold float32, first bool) float32 {
	v := score - threshold/2
	if first {
		return v
	}
	return min(v, 2*(score-threshold))
}

// judge scores a spot against every flight in earshot. The clearest is taken
// out of the picture before the next is looked for, so that two flights cannot
// both be recognized in one line.
func (s *search) judge(r sheets, at geo.LatLon, b *buffers) (float64, []found) {
	// Keep the first scores from the audibility check. Only erasing
	// a detected flight changes the sheet and calls for rescoring.
	var left []found
	for i := range s.flights {
		f := &s.flights[i]
		if near, ok := s.hear(r, f, at, b); ok {
			sheet, _ := r.of(f)
			v, p := sheet.Match(b.heard, b.weight, b.acc)
			left = append(left, found{f, v, p, near})
		}
	}
	var out []found
	total := 0.0
	own := false
	for len(left) > 0 && len(out) < maxMatches {
		var top found
		k := -1
		for i, m := range left {
			if own {
				m.score, m.pitch, m.near = s.match(r, m.f, at, b)
				left[i] = m
			}
			if k < 0 || m.score-s.detect(m.f) > top.score-s.detect(top.f) {
				top, k = m, i
			}
		}
		if k < 0 || top.score < s.detect(top.f) {
			break
		}
		total += float64(matchScore(top.score, s.detect(top.f), len(out) == 0))
		out = append(out, top)
		left = slices.DeleteFunc(left, func(m found) bool { return m.f == top.f || twins(m.f, top.f) })
		if len(left) == 0 {
			break
		}
		if !own {
			r, own = sheets{r.hum.Clone(), r.tone.Clone()}, true
		}
		s.hear(r, top.f, at, b)
		_, band := r.of(top.f)
		r.hum.Erase(b.heard, b.weight, band.Hz(top.pitch), band)
		r.tone.Erase(b.heard, b.weight, band.Hz(top.pitch), band)
	}
	for _, m := range left {
		if m.f.tone || m.f.either || m.near >= loud {
			continue // many jets only roar
		}
		if len(out) == maxMatches {
			// The loop stopped immediately after the last erasure.
			m.score, _, _ = s.match(r, m.f, at, b)
		}
		total -= float64(s.detect(m.f)-m.score) / 2
	}
	return total, out
}

func (s *search) leadAt(r sheets, at geo.LatLon, b *buffers) found {
	// The first climb only uses one flight. Avoid erasing its harmonics
	// and finding secondary flights until the listener has been placed.
	var top, fallback found
	for i := range s.flights {
		f := &s.flights[i]
		v, p, near := s.match(r, f, at, b)
		if v > fallback.score {
			fallback = found{f, v, p, near}
		}
		if v >= s.detect(f) && (top.f == nil || v-s.detect(f) > top.score-s.detect(top.f)) {
			top = found{f, v, p, near}
		}
	}
	if top.f == nil {
		top = fallback
	}
	return top
}

func (s *search) refine(r sheets, at geo.LatLon, b *buffers) Guess {
	return s.refineLead(r, at, s.leadAt(r, at, b), b)
}

func (s *search) refineLead(r sheets, at geo.LatLon, top found, b *buffers) Guess {
	if top.f == nil {
		return Guess{Spot: at}
	}
	// Give a single pass the same final resolution as several. Two
	// different paths can be very close in score even at 25 m spacing.
	steps := []float64{100, 50, 25, 10}
	at, _ = s.climb(r, at, []found{top}, steps, b)
	// Placed by its main flight, the spot shows which others are there too.
	total, all := s.judge(r, at, b)
	if len(all) > 1 {
		at, _ = s.climb(r, at, all, steps, b)
		total, all = s.judge(r, at, b)
	}
	return s.guess(r, at, total, all, b)
}

func (s *search) guess(r sheets, at geo.LatLon, total float64, all []found, b *buffers) Guess {
	g := Guess{Spot: at, Score: total, usual: [2]float32{s.detectHum, s.detectTone}}
	if len(all) == 1 && !all[0].f.tone && float64(s.frames)*sound.FrameHop <= 2*passReach {
		s.hear(r, all[0].f, at, b)
		g.sustained = r.hum.Sustained(b.heard, b.weight, all[0].pitch)
	}
	for _, m := range all {
		_, band := r.of(m.f)
		g.Clear += float64(m.score - s.detect(m.f))
		g.Matches = append(g.Matches, Match{m.f.track.Hex, m.f.track.Name(), band.Hz(m.pitch), float64(m.score), m.near})
	}
	return g
}

// sum is how well some flights fit at a spot together.
func (s *search) sum(r sheets, at geo.LatLon, in []found, b *buffers) (v float32) {
	for _, m := range in {
		x, _, _ := s.match(r, m.f, at, b)
		v += x
	}
	return v
}

// climb moves the spot to where the flights fit best.
func (s *search) climb(r sheets, at geo.LatLon, in []found, steps []float64, b *buffers) (geo.LatLon, float32) {
	return climb(at, steps, func(p geo.LatLon) float32 { return s.sum(r, p, in, b) })
}

func climb(at geo.LatLon, steps []float64, sum func(geo.LatLon) float32) (geo.LatLon, float32) {
	// The best score can only increase. An already visited spot can
	// never win again. Use exact coordinates as the frame moves.
	seen := map[geo.LatLon]struct{}{at: {}}
	best := sum(at)
	for _, step := range steps {
		for range 6 {
			fr := geo.NewFrame(at)
			moved := false
			for dy := -2.0; dy <= 2; dy++ {
				for dx := -2.0; dx <= 2; dx++ {
					if dx == 0 && dy == 0 { // already scored at the centre
						continue
					}
					p := fr.LatLon(dx*step, dy*step)
					if _, ok := seen[p]; ok {
						continue
					}
					seen[p] = struct{}{}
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
	return at, best
}
