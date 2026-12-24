package sound

import (
	"math"
	"slices"
	"sync"
)

// Clip is a mono recording that started at a known time.
type Clip struct {
	Start   float64 // unix seconds
	Rate    int
	Samples []float32
}

// Duration is the clip's length in seconds.
func (c Clip) Duration() float64 { return float64(len(c.Samples)) / float64(c.Rate) }

const (
	lowRate  = 2500 // Hz the clip is reduced to
	fftSize  = 8192
	winSize  = 2500 // one second
	FrameHop = 0.5  // seconds between frames
	BinWidth = float64(lowRate) / fftSize
	numBins  = 3670 // up to 1120 Hz
)

// Spectrogram is how much each frequency stands out from the noise around it,
// in standard deviations.
type Spectrogram struct {
	Start  float64 // unix seconds of the first frame's middle
	Frames [][]float32
}

// Time is when frame i was heard.
func (s *Spectrogram) Time(i int) float64 { return s.Start + float64(i)*FrameHop }

// Analyze measures a clip.
func Analyze(c Clip) *Spectrogram {
	x := reduce(c.Samples, c.Rate)
	hop := int(FrameHop * lowRate)
	s := &Spectrogram{Start: c.Start + float64(winSize)/2/lowRate}
	if len(x) < winSize {
		return s
	}
	n := (len(x)-winSize)/hop + 1
	s.Frames = make([][]float32, n)
	tw := twiddles(fftSize)
	var window [winSize]float64
	for k := range window {
		window[k] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(k)/(winSize-1))
	}
	parallel(n, func(i int) {
		buf := make([]complex128, fftSize)
		for k := range winSize {
			buf[k] = complex(x[i*hop+k]*window[k], 0)
		}
		fft(buf, tw)
		row := make([]float32, numBins)
		for b := range row {
			re, im := real(buf[b]), imag(buf[b])
			row[b] = float32(math.Log(re*re + im*im + 1e-20))
		}
		s.Frames[i] = row
	})
	s.whiten()
	return s
}

// levelWindow keeps an exact sorted copy of a small moving window.
type levelWindow struct {
	lo, hi int
	levels []float32
}

// Both ends advance together, by less than one window.
func (w *levelWindow) move(row []float32, lo, hi int) []float32 {
	v := w.levels
	if len(v) == 0 {
		v = append(v, row[lo:hi]...)
		slices.Sort(v)
	} else {
		for _, x := range row[w.lo:lo] {
			i, _ := slices.BinarySearch(v, x)
			v = slices.Delete(v, i, i+1)
		}
		for _, x := range row[w.hi:hi] {
			i, _ := slices.BinarySearch(v, x)
			v = slices.Insert(v, i, x)
		}
	}
	w.lo, w.hi, w.levels = lo, hi, v
	return v
}

// whiten removes the shape of the background: per frame, the level of the
// frequencies around each one, and per frequency, what stays put for half a
// minute, as mains hum and idling engines do but nothing flying past does.
func (s *Spectrogram) whiten() {
	const half, stride = 50, 8 // about 15 Hz to each side
	parallel(len(s.Frames), func(i int) {
		row := s.Frames[i]
		base := make([]float32, numBins/stride+2)
		var win levelWindow
		for k := range base {
			c := min(k*stride, numBins-1)
			w := win.move(row, max(0, c-half), min(numBins, c+half+1))
			base[k] = w[len(w)/2]
		}
		out := make([]float32, numBins)
		for b := range out {
			k, f := b/stride, float32(b%stride)/stride
			out[b] = row[b] - (base[k]*(1-f) + base[k+1]*f)
		}
		s.Frames[i] = out
	})
	parallel(numBins, func(b int) {
		const reach = int(15 / FrameHop)
		// Where nothing is steady, two fifths of the frames lie below this. With it
		// every frequency comes out at the same mean: a steady one left only a
		// little brighter adds up over an hour to a match for any slow aircraft.
		const usual = -0.305
		n := len(s.Frames)
		col := make([]float32, n)
		for i, f := range s.Frames {
			col[i] = f[b]
		}
		var win levelWindow
		last := -1
		steady := float32(0)
		for i, f := range s.Frames {
			if i%4 == 0 { // it changes slowly
				lo := max(0, min(i-reach, n-2*reach))
				if lo != last {
					last = lo
					w := win.move(col, lo, min(n, lo+2*reach))
					steady = w[len(w)*2/5] - usual
				}
			}
			// The log of noise power spreads by about 1.28.
			f[b] = min(5, max(-1.5, (col[i]-steady)/1.28))
		}
	})
}

// reduce lowers the sample rate to lowRate, filtering out what is above.
func reduce(in []float32, rate int) []float64 {
	ratio := float64(rate) / lowRate
	n := int(float64(len(in)) / ratio)
	out := make([]float64, n)
	const lobes = 12
	half := int(lobes * ratio)
	const cutoff = 0.9
	// A sample rate normally repeats a handful of fractional offsets.
	// Keep their exact floating point values, including rounding at large i.
	// Each worker handles a contiguous run with its own bounded filter bank.
	count := min(n, Workers())
	parallel(count, func(worker int) {
		filters := make(map[float64][]float64)
		var bank [256][]float64
		for i := worker * n / count; i < (worker+1)*n/count; i++ {
			c := float64(i) * ratio
			k0 := int(c)
			phase := c - float64(k0)
			weights := filters[phase]
			if weights == nil {
				if len(filters) == len(bank) {
					clear(filters)
				}
				weights = bank[len(filters)]
				if weights == nil {
					weights = make([]float64, 2*half+1)
					bank[len(filters)] = weights
				}
				for j := range weights {
					d := (float64(j-half) - phase) / ratio
					w := 0.5 + 0.5*math.Cos(math.Pi*d/(lobes+1))
					if z := math.Pi * d * cutoff; z != 0 {
						w *= math.Sin(z) / z
					}
					weights[j] = w
				}
				filters[phase] = weights
			}
			lo, hi := max(0, k0-half), min(len(in), k0+half+1)
			samples := in[lo:hi]
			weights = weights[lo-(k0-half):][:len(samples)]
			var sum, norm float64
			for j, v := range samples {
				w := weights[j]
				sum += w * float64(v)
				norm += w
			}
			out[i] = sum / norm
		}
	})
	return out
}

// Ridges is the spectrogram on a logarithmic frequency axis with harmonics
// folded onto their fundamental, so a hum of any pitch keeps one shape and
// only moves up or down.
type Ridges struct {
	Start  float64
	Hop    float64 // seconds between frames
	Frames [][]float32
	every  int // steps of LogStep between bins
	band   *Band
}

// Band is a kind of sound to look for.
type Band struct {
	low, high float64   // Hz emitted
	margin    float64   // room for the shift of a fast aircraft, each way, as a logarithm
	harmonics []float32 // how much each counts
	pitches   int       // how many fundamentals a curve is tried at
	bins      int
}

// LogStep is the resolution of ridges, in the natural logarithm: 0.2 Hz at 100 Hz.
const LogStep = 0.002

var (
	// Hum is what propellers and rotors make: a low note and its harmonics.
	Hum = newBand(45, 260, 0.42, 1, 0.9, 0.7, 0.5)
	// Tone is a lone high note, such as some jets whine.
	Tone = newBand(220, 640, 0.55, 1)
	// Pitches is scratch space enough for either band.
	Pitches = max(Hum.pitches, Tone.pitches)
)

func newBand(low, high, margin float64, harmonics ...float32) *Band {
	return &Band{low, high, margin, harmonics,
		int(math.Log(high/low) / LogStep), int((math.Log(high/low) + 2*margin) / LogStep)}
}

// Hz is the emitted frequency of pitch i.
func (b *Band) Hz(i int) float64 { return b.low * math.Exp(float64(i)*LogStep) }

// Ridge converts the spectrogram. blur widens every line by that many steps
// each way, to search with positions that are only roughly right.
func (s *Spectrogram) Ridge(band *Band, blur int) *Ridges {
	r := s.fold(band, blur, nil)
	r.center()
	return r
}

// RidgePair folds each frame once. Widen the raw lines before centering
// either set so the scores are identical to two independent Ridge calls.
func (s *Spectrogram) RidgePair(band *Band, blur int) (fine, coarse *Ridges) {
	fine = &Ridges{Start: s.Start, Hop: FrameHop, Frames: make([][]float32, len(s.Frames)), every: 1, band: band}
	wide := s.fold(band, blur, fine)
	wide.center()
	fine.center()
	return fine, wide.Thin()
}

func (s *Spectrogram) fold(band *Band, blur int, fine *Ridges) *Ridges {
	r := &Ridges{Start: s.Start, Hop: FrameHop, Frames: make([][]float32, len(s.Frames)), every: 1, band: band}
	parallel(len(s.Frames), func(i int) {
		in := s.Frames[i]
		row := make([]float32, band.bins)
		for b := range row {
			f := band.low * math.Exp(float64(b)*LogStep-band.margin)
			var sum float32
			for h, w := range band.harmonics {
				x := f * float64(h+1) / BinWidth
				if k := int(x); k+1 < len(in) {
					g := float32(x - float64(k))
					sum += w * (in[k]*(1-g) + in[k+1]*g)
				}
			}
			if band == Tone {
				sum -= company(in, f)
			}
			row[b] = sum
		}
		if fine != nil {
			fine.Frames[i] = row
			if blur <= 0 {
				row = slices.Clone(row)
			}
		}
		if blur > 0 {
			wide := make([]float32, len(row))
			for b := range wide {
				wide[b] = slices.Max(row[max(0, b-blur):min(len(row), b+blur+1)])
			}
			row = wide
		}
		r.Frames[i] = row
	})
	return r
}

// company is how much stands out at the frequencies that would go with f if it
// were a harmonic of a hum, which a lone tone is not.
func company(in []float32, f float64) float32 {
	const noise = 1 // as much is there by chance
	most := float32(noise)
	for _, m := range [...]float64{1. / 2, 2. / 3, 3. / 4, 4. / 3, 3. / 2, 2} {
		if k := int(f*m/BinWidth + 0.5); k > 0 && k+1 < len(in) {
			most = max(most, in[k-1], in[k], in[k+1])
		}
	}
	return most - noise
}

// Thin keeps every second frame and bin, for a search four times as fast. The
// ridges have to be blurred, or lines would slip between what is kept.
func (r *Ridges) Thin() *Ridges {
	out := &Ridges{Start: r.Start, Hop: r.Hop * 2, every: r.every * 2, band: r.band}
	for i := 0; i < len(r.Frames); i += 2 {
		f := r.Frames[i]
		row := make([]float32, len(f)/2)
		for b := range row {
			row[b] = f[b*2]
		}
		out.Frames = append(out.Frames, row)
	}
	return out
}

// Slice is the frames from one up to another. They are shared.
func (r *Ridges) Slice(from, to int) *Ridges {
	out := *r
	out.Start += float64(from) * r.Hop
	out.Frames = r.Frames[from:to]
	return &out
}

// center gives the noise a mean of zero and a deviation of one.
func (r *Ridges) center() {
	var n, sum, sq float64
	for _, f := range r.Frames {
		for _, v := range f {
			n++
			sum += float64(v)
			sq += float64(v) * float64(v)
		}
	}
	mean := sum / max(n, 1)
	dev := math.Sqrt(max(sq/max(n, 1)-mean*mean, 1e-9))
	for _, f := range r.Frames {
		for i, v := range f {
			f[i] = float32((float64(v) - mean) / dev)
		}
	}
}

func addScalar(acc, a, b, c, d []float32, w [4]float32) {
	a, b, c, d = a[:len(acc)], b[:len(acc)], c[:len(acc)], d[:len(acc)]
	for k := range acc {
		acc[k] += w[0]*a[k] + w[1]*b[k] + w[2]*c[k] + w[3]*d[k]
	}
}

// Match finds the pitch at which a modelled curve covers the brightest line.
// heard has one entry per frame; weight, how much each frame counts. acc is
// scratch space of Pitches entries.
func (r *Ridges) Match(heard []Heard, weight, acc []float32) (score float32, pitch int) {
	acc = acc[:r.band.pitches/r.every]
	clear(acc)
	step := LogStep * float64(r.every)
	var norm float32
	// Four frames at a time, as writing the sums is what takes long.
	var rows [4][]float32
	var ws [4]float32
	held := 0
	for i, w := range weight {
		if w == 0 {
			continue
		}
		off := int((math.Log(heard[i].Shift)+r.band.margin)/step + 0.5)
		if off < 0 || off+len(acc) > len(r.Frames[i]) {
			continue
		}
		norm += w * w
		rows[held], ws[held] = r.Frames[i][off:off+len(acc)], w
		if held++; held == 4 {
			held = 0
			a, b, c, d := rows[0][:len(acc)], rows[1][:len(acc)], rows[2][:len(acc)], rows[3][:len(acc)]
			addRows(acc, a, b, c, d, ws)
		}
	}
	for j := range held {
		w := ws[j]
		for k, v := range rows[j] {
			acc[k] += w * v
		}
	}
	if norm == 0 {
		return 0, 0
	}
	for k, v := range acc {
		if v > score {
			score, pitch = v, k
		}
	}
	return score / float32(math.Sqrt(float64(norm))), pitch * r.every
}

// Sustained measures how well a hum can be followed through the whole
// recording, giving approach and departure as much weight as the loudest
// part. Allow up to 4% variation around the fitted pitch. Each half-second
// it can move by one bin (0.2%), at a cost of one noise standard deviation.
// A track missing part of the pass can't be compared this way.
func (r *Ridges) Sustained(heard []Heard, weight []float32, pitch int) float64 {
	if len(weight) == 0 || r.every != 1 {
		return 0
	}
	const radius = 20
	var sums [2*radius + 1]float32
	for i, w := range weight {
		if w == 0 {
			return 0
		}
		start := int((math.Log(heard[i].Shift)+r.band.margin)/LogStep+0.5) + pitch - radius
		if start < 0 || start+len(sums) > len(r.Frames[i]) {
			return 0
		}
		row := r.Frames[i][start : start+len(sums)]
		// Dynamic programming. Keep the previous frame's left neighbour
		// while overwriting the scores from left to right.
		left := sums[0]
		for k, v := range sums[:] {
			right := sums[min(k+1, len(sums)-1)]
			sums[k] = max(v, max(left, right)-1) + row[k]
			left = v
		}
	}
	return float64(slices.Max(sums[:])) / math.Sqrt(float64(len(weight)))
}

// Erase removes a sound that was matched in a band, with the harmonics and
// subharmonics that folding leaves of it, so another flight cannot claim it. It
// is for ridges that are not thinned.
func (r *Ridges) Erase(heard []Heard, weight []float32, hz float64, in *Band) {
	var multiples []float64
	switch {
	case in == Tone && r.band == Tone:
		multiples = []float64{1}
	case in == Tone:
		multiples = []float64{1, 0.5, 1. / 3, 0.25}
	case r.band == Tone:
		multiples = []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	default:
		multiples = []float64{1, 2, 3, 4, 0.5, 1.5, 1. / 3, 2. / 3, 4. / 3, 0.25, 0.75}
	}
	const wide = 10
	for i, w := range weight {
		if w == 0 {
			continue
		}
		r.Frames[i] = slices.Clone(r.Frames[i]) // it may be another's too
		c := math.Log(heard[i].Shift*hz/r.band.low) + r.band.margin
		for _, m := range multiples {
			b := int((c+math.Log(m))/LogStep + 0.5)
			for k := max(0, b-wide); k <= min(r.band.bins-1, b+wide); k++ {
				r.Frames[i][k] = min(0, r.Frames[i][k])
			}
		}
	}
}

// Clone returns ridges that can be erased from without changing these. They
// share the frames that nothing is erased from.
func (r *Ridges) Clone() *Ridges {
	return &Ridges{r.Start, r.Hop, slices.Clone(r.Frames), r.every, r.band}
}

func parallel(n int, fn func(int)) { Parallel(n, func(_, i int) { fn(i) }) }

// Parallel calls fn for 0 to n-1 on every core, with the number of the worker.
func Parallel(n int, fn func(worker, i int)) {
	var wg sync.WaitGroup
	next := make(chan int, 64)
	for w := range workers {
		wg.Go(func() {
			for i := range next {
				fn(w, i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}
