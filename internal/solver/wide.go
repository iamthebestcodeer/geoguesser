package solver

import (
	"context"
	"errors"
	"log"
	"math"
	"os"
	"slices"
	"sort"
	"sync/atomic"
	"time"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// The wide search starts from the sound: it lists every straight pass that the
// recording may hold, by speed, distance and moment, whatever flew. Each flight
// then says where one would have to stand to hear it pass like that, which costs
// next to nothing, so all the flights of the world and many clocks can be tried.
// Where several passes put the listener in one place, the flights' real paths
// are compared with the sound as in Solve.
const (
	passTime  = 1.0    // seconds between the moments tried
	passReach = 150.0  // seconds of a pass looked at, each way
	passFaint = 0.25   // share of the loudest below which a pass is left out
	perHum    = 150    // passes kept for each speed
	perTone   = 50     // and of jets, which are many
	cell      = 1500.0 // metres within which passes may count as at one place
	clockStep = 4.0    // seconds between the clocks tried
	leastVote = 4.0    // score that a pass needs, above the usual, to count for a place
	perClock  = 240    // places that a clock may put forward at most
	glances   = 15000  // and all of them together
	perArea   = 60     // and of them, so many of one area, or busy skies would take all
	perPair   = 4      // places left to any two flights, which can fit at many clocks
	speakers  = 6      // flights that a place is first looked at with
	hopeful   = 400    // places compared with the sound roughly
	closely   = 40     // and closely
)

// speeds and distances of the passes looked for, in metres per second and metres.
var (
	humSpeeds  = steps(28, 190, 1.13)
	toneSpeeds = steps(60, 260, 1.13)
	humDists   = steps(120, 8000, 1.22)
	toneDists  = steps(400, 8000, 1.22)
)

func steps(from, to, by float64) (out []float64) {
	for v := from; v < to*math.Sqrt(by); v *= by {
		out = append(out, v)
	}
	return out
}

// pass is a straight pass that the sound may hold.
type pass struct {
	at    float64 // seconds into the frames that its nearest moment is heard
	dist  float64
	pitch float64 // logarithm of the Hz made
	score float32
}

// left is when its nearest moment's sound was made.
func (p pass) left() float64 { return p.at - p.dist/338 }

// same tells whether two passes may be one line in the sound: about the same
// pitch, or its octave, at about the same time.
func (v vote) same(o vote) bool {
	if v.tone != o.tone || math.Abs(float64(v.at-o.at)) > 60 {
		return false
	}
	d := math.Abs(float64(v.pitch - o.pitch))
	return min(d, math.Abs(d-math.Ln2)) < 0.12
}

// passes measures every straight pass, and what the sound gives for nothing. The
// result holds the best for each speed, by when they were made.
func passes(ctx context.Context, r *sound.Ridges, speeds, dists []float64, most int, progress func(float64)) ([][]pass, float32) {
	n := len(r.Frames)
	times := int(float64(n)*r.Hop/passTime) + 1
	scores, pitches := make([][]float32, len(speeds)*len(dists)), make([][]int16, len(speeds)*len(dists))
	var done atomic.Int64
	sound.Parallel(len(scores), func(_, i int) {
		v, d := speeds[i/len(dists)], dists[i%len(dists)]
		const c = 338.0
		half := int(passReach / r.Hop)
		shape, loud := make([]sound.Heard, 0, 2*half+1), make([]float32, 0, 2*half+1)
		first := 0
		for k := -half; k <= half; k++ {
			// The sound heard then left at s, where s + dist(s)/c = then + d/c.
			t := float64(k)*r.Hop + d/c
			s := (c*c*t - math.Sqrt(c*c*v*v*t*t+d*d*(c*c-v*v))) / (c*c - v*v)
			dist := math.Hypot(d, v*s)
			if d/dist < passFaint {
				if len(shape) == 0 {
					first = k + 1
				}
				continue
			}
			shape = append(shape, sound.Heard{Shift: c / (c + v*v*s/dist), Distance: dist, OK: true})
			loud = append(loud, float32(d/dist))
		}
		acc := make([]float32, sound.Pitches)
		row, tune := make([]float32, times), make([]int16, times)
		// The slower the pitch falls, the less a moment sooner or later matters.
		for t := 0; t < len(row); t += min(6, max(1, int(d/v/8/passTime))) {
			if ctx.Err() != nil {
				return
			}
			at := int(float64(t)*passTime/r.Hop+0.5) + first
			a, b := max(0, -at), min(len(shape), n-at)
			// Part of the fall has to be there.
			if b-a < int(12/r.Hop) || b <= -first || a > -first {
				continue
			}
			var k int
			row[t], k = r.Slice(at+a, at+b).Match(shape[a:b], loud[a:b], acc)
			tune[t] = int16(k)
		}
		scores[i], pitches[i] = row, tune
		progress(float64(done.Add(1)) / float64(len(scores)))
	})
	if ctx.Err() != nil {
		return nil, 0
	}
	var all []float32
	for _, row := range scores {
		for _, v := range row {
			if v != 0 {
				all = append(all, v)
			}
		}
	}
	usual := float32(leastDetect)
	if len(all) > 0 {
		slices.Sort(all)
		usual = max(usual, all[len(all)*9/10])
	}
	out := make([][]pass, len(speeds))
	for v := range speeds {
		for d := range dists {
			row := scores[v*len(dists)+d]
			for t, s := range row {
				if s <= usual {
					continue
				}
				top := true
				for dd := max(0, d-1); dd <= min(len(dists)-1, d+1) && top; dd++ {
					o := scores[v*len(dists)+dd]
					for dt := max(0, t-6); dt <= min(len(row)-1, t+6); dt++ {
						if o[dt] > s {
							top = false
							break
						}
					}
				}
				if top {
					out[v] = append(out[v], pass{float64(t) * passTime, dists[d], float64(pitches[v*len(dists)+d][t]) * sound.LogStep, s})
				}
			}
		}
		slices.SortFunc(out[v], func(a, b pass) int { return cmp(float64(b.score), float64(a.score)) })
		out[v] = out[v][:min(len(out[v]), most)]
		slices.SortFunc(out[v], func(a, b pass) int { return cmp(a.left(), b.left()) })
	}
	return out, usual
}

// vote is one flight's word for a place.
type vote struct {
	x, y  float64 // metres, on a map of the area
	f     int32
	at    float32 // when in the sound
	give  float32 // metres it may be off by
	pitch float32
	tone  bool
	score float32
}

func (s *search) addCoarse(tracks []flights.Track, clip sound.Clip, rough AirAt) {
	for _, t := range tracks {
		sound.SearchPaths(t.Points, func(p *sound.Path, full func() *sound.Path) {
			first := len(s.flights)
			s.fly(t, p, clip, rough)
			for i := first; i < len(s.flights); i++ {
				s.flights[i].full = full
			}
		})
	}
}

// SolveWide is Solve for a recording whose time is only known to within slack
// seconds each way, which tracks must cover too, and for any number of flights: the
// whole world's will do. rough tells the air for the first search, without waiting; air may
// take its time, for it is asked for few places.
func SolveWide(ctx context.Context, clip sound.Clip, slack float64, tracks []flights.Track, area geo.Box, terrain *geo.Terrain, rough, air AirAt, progress func(float64)) (Answer, error) {
	return (&Recording{Clip: clip}).SolveWide(ctx, slack, tracks, area, terrain, rough, air, progress)
}

// SolveWide reuses the recording's measurements for later searches.
func (rec *Recording) SolveWide(ctx context.Context, slack float64, tracks []flights.Track, area geo.Box, terrain *geo.Terrain, rough, air AirAt, progress func(float64)) (Answer, error) {
	clip := rec.Clip
	began := time.Now()
	stage := func(name string) {
		if os.Getenv("GEOGUESSER_TIMES") != "" {
			log.Printf("%s after %s", name, time.Since(began).Round(100*time.Millisecond))
		}
	}
	if progress == nil {
		progress = func(float64) {}
	}
	rec.measure()
	s := &search{start: rec.fine.hum.Start, frames: len(rec.fine.hum.Frames), terrain: terrain, detectHum: leastDetect, detectTone: leastDetect}
	if s.frames == 0 {
		return Answer{}, errors.New("the recording is too short")
	}
	s.addCoarse(tracks, clip, rough)
	coarse := rec.coarse
	hums, usualHum := passes(ctx, coarse.hum, humSpeeds, humDists, perHum, func(f float64) { progress(0.2 * f) })
	tones, usualTone := passes(ctx, coarse.tone, toneSpeeds, toneDists, perTone, func(f float64) { progress(0.2 + 0.1*f) })
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	s.detectHum, s.detectTone = usualHum, usualTone
	stage("passes")
	// These cannot vote even at exactly the right speed. Keep the
	// original order of the remaining passes for tied votes.
	for _, list := range []struct {
		rows  [][]pass
		usual float32
	}{{hums, usualHum}, {tones, usualTone}} {
		for i, row := range list.rows {
			list.rows[i] = slices.DeleteFunc(row, func(p pass) bool { return p.score-list.usual < leastVote })
		}
	}

	n := int(math.Ceil(slack / clockStep)) // none, with the time known
	found := make([][]spot, 2*n+1)
	clock := func(i int) float64 { return min(slack, max(-slack, float64(i-n)*clockStep)) }
	buckets := s.ballotIndex(len(found), clock)
	most := min(perClock, max(1, glances/len(found)))
	var done atomic.Int64
	sound.Parallel(len(found), func(_, i int) {
		if ctx.Err() == nil {
			found[i] = s.ballot(clock(i), buckets[i/clocksPerBucket], hums, tones, area, most)
		}
		progress(0.3 + 0.3*float64(done.Add(1))/float64(len(found)))
	})
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	stage("ballots")
	places := slices.Concat(found...)
	tried := len(s.flights) * len(found)
	if len(places) == 0 {
		return Answer{Took: time.Since(began), Tried: tried, Slack: slack}, ErrNothing
	}

	// Only what flew near each place matters from here on.
	bufs := make([]buffers, sound.Workers())
	for i := range bufs {
		bufs[i] = buffers{make([]sound.Heard, s.frames), make([]float32, s.frames), make([]float32, sound.Pitches)}
	}
	// First a look at whether the flights that speak for a place really fit. For
	// the blurred lines, the paths as they are will do.
	done.Store(0)
	sound.Parallel(len(places), func(w, i int) {
		if ctx.Err() == nil {
			places[i] = s.glance(coarse, places[i], &bufs[w])
		}
		progress(0.6 + 0.1*float64(done.Add(1))/float64(len(places)))
	})
	stage("glanced")
	places = varied(places, hopeful)
	done.Store(0)
	sound.Parallel(len(places), func(w, i int) {
		if ctx.Err() != nil {
			return
		}
		near := s.around(places[i])
		places[i] = near.settle(coarse, places[i], slack, &bufs[w])
		progress(0.7 + 0.1*float64(done.Add(1))/float64(len(places)))
	})
	stage("settled")
	// Then what each comes to on the sharp lines, where it is, and only the best of
	// those moved to where they fit.
	fine := rec.fine
	done.Store(0)
	sound.Parallel(len(places), func(w, i int) {
		if ctx.Err() == nil && places[i].score > 0 {
			sum, _ := s.around(places[i]).at(places[i].clock).judge(fine, places[i].at, &bufs[w])
			places[i].score = float32(sum)
		}
		progress(0.8 + 0.05*float64(done.Add(1))/float64(len(places)))
	})
	stage("judged")
	places = varied(places, closely)
	guesses := make([]Guess, len(places))
	done.Store(0)
	// Real ground and air, where the few places left are.
	refine := func(w int, p spot) Guess {
		near := s.around(p)
		terrain.Load(ctx, p.at)
		above := air(p.at, s.start+p.clock)
		for k := range near.flights {
			near.flights[k].air = above
		}
		g := near.at(p.clock).refine(fine, p.at, &bufs[w])
		g.Clock = p.clock
		return g
	}
	sound.Parallel(len(places), func(w, i int) {
		if ctx.Err() == nil && places[i].score > 0 {
			guesses[i] = refine(w, places[i])
		}
		progress(0.85 + 0.05*float64(done.Add(1))/float64(len(places)))
	})
	slices.SortFunc(guesses, func(a, b Guess) int { return cmp(b.Score, a.Score) })
	stage("refined")
	last := min(len(guesses), timed)
	done.Store(0)
	sound.Parallel(last, func(w, i int) {
		if g := guesses[i]; ctx.Err() == nil && len(g.Matches) > 0 {
			near := s.around(spot{at: g.Spot, clock: g.Clock})
			above := air(g.Spot, s.start+g.Clock)
			for k := range near.flights {
				near.flights[k].air = above
			}
			guesses[i] = near.time(fine, g, slack, &bufs[w])
		}
		progress(0.9 + 0.1*float64(done.Add(1))/float64(last))
	})
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	return conclude(guesses, Answer{Took: time.Since(began), Tried: tried, Slack: slack})
}

// Index a few minutes of clock hypotheses together. Use the exact
// floating-point comparisons from ballot at both ends of each bucket.
const clocksPerBucket = 32

func (s *search) ballotIndex(n int, clock func(int) float64) [][]int {
	bins := make([][]int, (n+clocksPerBucket-1)/clocksPerBucket)
	duration := float64(s.frames) * sound.FrameHop
	for i := range s.flights {
		path := s.flights[i].path
		lo := sort.Search(len(bins), func(b int) bool {
			last := min(n, (b+1)*clocksPerBucket) - 1
			return s.start+clock(last)+duration >= path.Start
		})
		for j := lo; j < len(bins) && s.start+clock(j*clocksPerBucket)-Before <= path.End(); j++ {
			bins[j] = append(bins[j], i)
		}
	}
	return bins
}

// ballot has every flight say, for one clock, where the passes it may have made
// would have been heard, and returns the places that several agree on: with the
// time open, one alone would leave its whole path.
func (s *search) ballot(clock float64, indices []int, hums, tones [][]pass, area geo.Box, most int) []spot {
	var votes []vote
	start := s.start + clock
	end := start + float64(s.frames)*sound.FrameHop
	for _, i := range indices {
		f := &s.flights[i]
		if f.path.End() < start-Before || f.path.Start > end {
			continue
		}
		who := int32(i)
		if f.either && f.tone {
			who-- // it speaks once, whatever it is
		}
		list, speeds := hums, humSpeeds
		if f.tone {
			list, speeds = tones, toneSpeeds
		}
		// The speed changes little, so one look every so often tells which passes.
		const every = 20.0
		for t := max(f.path.Start, start-Before); t < min(f.path.End(), end); t += every {
			_, vel := f.path.At(t + every/2)
			v := math.Hypot(vel.X, vel.Y)
			k := int(math.Round(math.Log(v/speeds[0]) / math.Log(speeds[1]/speeds[0])))
			if v < speeds[0]*0.9 || k < 0 || k >= len(speeds) {
				continue
			}
			// The speed that counts is through the air, which the wind makes differ.
			for kk := max(0, k-1); kk <= min(len(speeds)-1, k+1); kk++ {
				first, _ := slices.BinarySearchFunc(list[kk], t-start, func(p pass, t float64) int { return cmp(p.left(), t) })
				for _, p := range list[kk][first:] {
					left := start + p.left()
					if left >= t+every {
						break
					}
					score := p.score - s.detect(f) // or many faint ones would outvote a clear one
					if kk != k {
						score *= 0.9
					}
					if score < leastVote {
						continue
					}
					pos, vel := f.path.At(left)
					at := f.path.Frame.LatLon(pos.X, pos.Y)
					up := pos.Z - s.terrain.Rough(at)
					if up > p.dist*1.12 {
						continue // it was never that near
					}
					off := math.Sqrt(max(0, p.dist*p.dist-up*up))
					h := max(1, math.Hypot(vel.X, vel.Y))
					for _, side := range [2]float64{1, -1} {
						q := f.path.Frame.LatLon(pos.X-vel.Y/h*off*side, pos.Y+vel.X/h*off*side)
						if !area.Contains(q) {
							continue
						}
						x, y := globe(q)
						votes = append(votes, vote{x, y, who, float32(p.at), float32(250 + 0.1*p.dist), float32(p.pitch), f.tone, score})
						if off < 200 {
							break
						}
					}
				}
			}
		}
	}
	if len(votes) == 0 {
		return nil
	}
	// By strip and then along it, so that neighbours are found by looking on.
	strip := func(v vote) int { return int(math.Floor(v.y / cell)) }
	slices.SortFunc(votes, func(a, b vote) int {
		if a, b := strip(a), strip(b); a != b {
			return a - b
		}
		return cmp(a.x, b.x)
	})
	begins := map[int][2]int{}
	for i := 0; i < len(votes); {
		j := i
		for j < len(votes) && strip(votes[j]) == strip(votes[i]) {
			j++
		}
		begins[strip(votes[i])] = [2]int{i, j}
		i = j
	}
	var out []spot
	var best []vote
	usual := newCrowd(votes)
	for _, v := range votes {
		best = append(best[:0], v)
		for st := strip(v) - 1; st <= strip(v)+1; st++ {
			b, ok := begins[st]
			if !ok {
				continue
			}
			part := votes[b[0]:b[1]]
			// A degree of longitude is shorter away from the equator.
			narrow := math.Max(0.05, math.Cos(v.y/metres))
			wide := cell / narrow
			i, _ := slices.BinarySearchFunc(part, v.x-wide, func(o vote, x float64) int { return cmp(o.x, x) })
			for ; i < len(part) && part[i].x <= v.x+wide; i++ {
				o := part[i]
				if o.f == v.f || math.Hypot((o.x-v.x)*narrow, o.y-v.y) > min(cell, float64(o.give+v.give)) {
					continue
				}
				// Each flight counts once, and so does each line in the sound.
				add := true
				for k := range best {
					if best[k].f == o.f || best[k].same(o) {
						if add = false; k > 0 && o.score > best[k].score {
							best[k] = o
						}
						break
					}
				}
				if add {
					best = append(best, o)
				}
			}
		}
		if len(best) < 2 {
			continue
		}
		var sum, x, y, all float64
		for _, o := range best {
			sum += float64(o.score*o.score) * usual.surprise(o, min(cell, float64(o.give+v.give)))
			k := 1 / float64(o.give*o.give) // the surer ones count more
			x, y, all = x+o.x*k, y+o.y*k, all+k
		}
		x, y = x/all, y/all
		slices.SortFunc(best, func(a, b vote) int { return cmp(float64(b.score), float64(a.score)) })
		by := make([]uint32, 0, speakers)
		for _, o := range best[:min(len(best), speakers)] {
			by = append(by, s.flights[o.f].track.Hex)
		}
		out = append(out, spot{at: geo.LatLon{Lat: y / metres * 180 / math.Pi, Lon: x / metres * 180 / math.Pi}, clock: clock, score: float32(sum), by: by})
	}
	// The most of one place are the same.
	slices.SortFunc(out, func(a, b spot) int { return cmp(float64(b.score), float64(a.score)) })
	return spread(out, most)
}

const metres = 6371000.0 // to a radian

func globe(p geo.LatLon) (x, y float64) {
	return p.Lon * math.Pi / 180 * metres, p.Lat * math.Pi / 180 * metres
}

// crowd holds how good the votes are around each block of an area. Where many
// aircraft fly, some fit any sound anywhere by chance, and say little by it.
type crowd map[[2]int][]float32

const block = 20000.0 // metres

func blockOf(x, y float64) [2]int {
	row := math.Round(y / block)
	return [2]int{int(math.Floor(x * max(0.05, math.Cos(row*block/metres)) / block)), int(row)}
}

func newCrowd(votes []vote) crowd {
	c := crowd{}
	for _, v := range votes {
		k := blockOf(v.x, v.y)
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				n := [2]int{k[0] + dx, k[1] + dy}
				c[n] = append(c[n], v.score)
			}
		}
	}
	for _, l := range c {
		slices.Sort(l)
	}
	return c
}

// surprise is how unlikely a vote as good, that near a place, is by chance there:
// minus the logarithm of the odds.
func (c crowd) surprise(v vote, within float64) float64 {
	l := c[blockOf(v.x, v.y)]
	i, _ := slices.BinarySearch(l, v.score)
	usual := float64(len(l)-i+1) / (9 * block * block) * math.Pi * within * within
	return -math.Log(1 - math.Exp(-usual))
}

// around is the search with only the flights that came near a place, their paths
// in full.
func (s *search) around(p spot) *search {
	c := *s
	c.flights = nil
	const far = 1.7 * audible
	start := s.start + p.clock
	end := start + float64(s.frames)*sound.FrameHop
	for _, f := range s.flights {
		// A little to spare, for the clock to be moved.
		if f.path.End() < start-Before-60 || f.path.Start > end+60 || !f.path.Near(p.at, far) {
			continue
		}
		if f.full != nil {
			f.path = f.full()
			f.full = nil
		}
		c.flights = append(c.flights, f)
	}
	return &c
}

// spread keeps the best places apart from each other, and not too many of one
// area. They have to be sorted.
func spread(in []spot, n int) []spot {
	var out []spot
	area, taken := map[[2]int]int{}, map[[2]int][]geo.LatLon{}
	key := func(p geo.LatLon, size float64) [2]int {
		x, y := globe(p)
		return [2]int{int(math.Floor(x * math.Cos(p.Lat*math.Pi/180) / size)), int(math.Floor(y / size))}
	}
	for _, c := range in {
		if len(out) == n {
			break
		}
		wide, small := key(c.at, 60000), key(c.at, 2000)
		if area[wide] >= perArea || slices.ContainsFunc(taken[small], func(o geo.LatLon) bool { return geo.Distance(o, c.at) < apart }) {
			continue
		}
		area[wide]++
		taken[small] = append(taken[small], c.at)
		out = append(out, c)
	}
	return out
}

// hears is how well a flight fits at the best of some spots, above what counts as
// recognizing it.
func (s *search) hears(r sheets, f *flight, at []geo.LatLon, b *buffers) (v vote) {
	v.tone = f.tone
	for _, p := range at {
		score, k, near := s.match(r, f, p, b)
		if score -= s.detect(f); score <= v.score {
			continue
		}
		v.score, v.pitch = score, float32(float64(k)*sound.LogStep)
		for i, h := range b.heard {
			if b.weight[i] > 0 && h.Distance <= near {
				v.at = float32(float64(i) * r.hum.Hop)
				break
			}
		}
	}
	return v
}

// glance is how well the flights that speak for a place fit thereabouts, each
// where it fits best.
func (s *search) glance(r sheets, p spot, b *buffers) spot {
	fr := geo.NewFrame(p.at)
	var spots []geo.LatLon
	for _, d := range [][2]float64{{0, 0}, {300, 300}, {300, -300}, {-300, 300}, {-300, -300}} {
		spots = append(spots, fr.LatLon(d[0], d[1]))
	}
	p.score, p.main = s.at(p.clock).total(r, spots, p.by, b)
	return p
}

// total is how well flights fit at the best of some spots together, those of by
// or all if that is nil, and the two that fit best.
func (s *search) total(r sheets, at []geo.LatLon, by []uint32, b *buffers) (float32, [2]uint32) {
	var in []vote
	for i := range s.flights {
		if f := &s.flights[i]; by == nil || slices.Contains(by, f.track.Hex) {
			if v := s.hears(r, f, at, b); v.score > 0 {
				v.f = int32(i)
				in = append(in, v)
			}
		}
	}
	// Of each line in the sound, the clearest only.
	slices.SortFunc(in, func(a, b vote) int { return cmp(float64(b.score), float64(a.score)) })
	var sum float32
	var main []uint32
	for i, v := range in {
		if slices.ContainsFunc(in[:i], func(o vote) bool { return v.same(o) || twins(&s.flights[v.f], &s.flights[o.f]) }) {
			continue
		}
		sum += v.score
		if hex := s.flights[v.f].track.Hex; len(main) < 2 && !slices.Contains(main, hex) {
			main = append(main, hex)
		}
	}
	slices.Sort(main)
	var two [2]uint32
	copy(two[:], main)
	return sum, two
}

// varied is distinct, with not too many that rest on the same two flights.
func varied(in []spot, n int) []spot {
	taken := map[[2]uint32]int{}
	var out []spot
	for _, p := range distinct(in, len(in)) {
		if len(out) == n {
			break
		}
		if taken[p.main] < perPair {
			taken[p.main]++
			out = append(out, p)
		}
	}
	return out
}

// settle moves a place, roughly right, to where the flights that speak for it fit
// best on the blurred lines, and scores it by all that it hears.
func (s *search) settle(r sheets, p spot, slack float64, b *buffers) spot {
	total := func(at geo.LatLon, clock float64, by []uint32) float32 {
		v, _ := s.at(clock).total(r, []geo.LatLon{at}, by, b)
		return v
	}
	p.score = total(p.at, p.clock, p.by)
	for _, step := range []float64{400, 200} {
		for range 4 {
			moved := false
			fr := geo.NewFrame(p.at)
			for dy := -1.0; dy <= 1; dy++ {
				for dx := -1.0; dx <= 1; dx++ {
					at := fr.LatLon(dx*step, dy*step)
					if v := total(at, p.clock, p.by); v > p.score {
						p.at, p.score, moved = at, v, true
					}
				}
			}
			for _, dt := range []float64{-step / 200, step / 200} {
				if math.Abs(p.clock+dt) > slack {
					continue
				}
				if v := total(p.at, p.clock+dt, p.by); v > p.score {
					p.clock, p.score, moved = p.clock+dt, v, true
				}
			}
			if !moved {
				break
			}
		}
	}
	p.score, p.main = s.at(p.clock).total(r, []geo.LatLon{p.at}, nil, b)
	return p
}
