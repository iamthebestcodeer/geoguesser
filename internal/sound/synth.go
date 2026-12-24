package sound

import (
	"math"
	"math/rand/v2"
	"os"
	"runtime"
	"strconv"
)

// Leave a processor for the desktop. Bound scratch memory on large
// machines, and let users lower the limit for background work.
var workers = workerCount(runtime.GOMAXPROCS(0), os.Getenv("GEOGUESSER_WORKERS"))

func workerCount(cpus int, limit string) int {
	n := min(8, max(1, cpus-1))
	if v, err := strconv.Atoi(limit); err == nil && v > 0 {
		return min(n, v)
	}
	return n
}

// LimitWorkers lowers the initial CPU budget. Call only at startup,
// before starting any background work or allocating worker buffers.
func LimitWorkers(limit int) {
	if limit > 0 {
		workers = min(workers, limit)
	}
}

// Workers is how many goroutines Parallel uses.
func Workers() int { return workers }

// Source is an aircraft to simulate.
type Source struct {
	Path  *Path
	Pitch float64 // Hz of the blades passing
	Gain  float64 // 1 for a light propeller aircraft
	Air   *Air    // between it and the ground
	Tone  bool    // a lone note without harmonics
}

// SynthRate is the sample rate of simulated clips.
const SynthRate = 8000

// Synthesize makes the recording a microphone at a spot would have made of the
// sources, in outdoor noise. noise 1 is a quiet yard.
func Synthesize(sources []Source, at func(*Path) Vec, start, seconds, noise float64, seed uint64) Clip {
	return synthesize(sources, at, start, seconds, noise, seed, false)
}

// SynthesizeIndoors is the same behind closed windows, among a household's own
// sounds. The walls hold back high notes more than low ones; how loud the
// aircraft is over the rest is still up to noise.
func SynthesizeIndoors(sources []Source, at func(*Path) Vec, start, seconds, noise float64, seed uint64) Clip {
	return synthesize(sources, at, start, seconds, noise, seed, true)
}

func synthesize(sources []Source, at func(*Path) Vec, start, seconds, noise float64, seed uint64, indoors bool) Clip {
	rng := rand.New(rand.NewPCG(seed, 1))
	n := int(seconds * SynthRate)
	mix := make([]float64, n)
	const step = 0.05
	block := int(step * SynthRate)
	heard := make([]Heard, n/block+2)
	for _, s := range sources {
		s.Path.Hear(at(s.Path), start, step, s.Air, heard)
		var amp, phase [8]float64
		sum := 0.0
		for h := range amp {
			amp[h] = math.Pow(float64(h+1), -0.8) * (0.6 + 0.8*rng.Float64())
			if indoors {
				amp[h] *= math.Pow(s.Pitch*float64(h+1)/100, -0.66) // 4 dB an octave
			}
			phase[h] = rng.Float64()
			if s.Tone && h > 0 {
				amp[h] = 0
			}
			sum += amp[h]
		}
		turn := 0.0
		for i := range mix {
			k, f := i/block, float64(i%block)/float64(block)
			a, b := heard[k], heard[k+1]
			turn += s.Pitch * lerp(a.Shift, b.Shift, f) / SynthRate
			if !a.OK || !b.OK {
				continue
			}
			r := lerp(a.Distance, b.Distance, f)
			v := 0.0
			for h := range amp {
				// Air absorbs high harmonics over distance.
				v += amp[h] * math.Exp(-r*float64(h+1)/25000) * math.Sin(2*math.Pi*(turn*float64(h+1)+phase[h]))
			}
			mix[i] += s.Gain * v / sum * 700 / max(r, 100)
		}
	}
	// Outdoor noise is strongest at the bottom: leaky-integrated white noise,
	// swelling as wind does.
	var brown, gust float64
	peak := 0.0
	for i := range mix {
		brown = 0.97*brown + rng.NormFloat64()
		gust = 0.9999*gust + 0.014*rng.NormFloat64()
		mix[i] += noise * (0.012*brown + 0.02*rng.NormFloat64()) * math.Exp(0.25*gust)
		peak = max(peak, math.Abs(mix[i]))
	}
	if indoors {
		household(mix, rng)
		peak = 0
		for _, v := range mix {
			peak = max(peak, math.Abs(v))
		}
	}
	out := make([]float32, n)
	for i, v := range mix {
		out[i] = float32(v / peak * 0.8)
	}
	return Clip{Start: start, Rate: SynthRate, Samples: out}
}

// household adds mains hum, two fans, a refrigerator that comes and goes, and
// somebody talking about a third of the time.
func household(mix []float64, rng *rand.Rand) {
	const dt = 1.0 / SynthRate
	// buzz adds a note with harmonics. pitch and level are asked once every
	// hundredth of a second.
	buzz := func(harmonics int, pitch, level func(t float64) float64) {
		amp, phase := make([]float64, harmonics), make([]float64, harmonics)
		for h := range amp {
			amp[h], phase[h] = (0.3+rng.Float64())/float64(h+1), rng.Float64()
		}
		turn, f, l := 0.0, 0.0, 0.0
		for i := range mix {
			if i%(SynthRate/100) == 0 {
				f, l = pitch(float64(i)*dt), level(float64(i)*dt)
			}
			turn += f * dt
			if l == 0 {
				continue
			}
			for h, a := range amp {
				mix[i] += l * a * math.Sin(2*math.Pi*(turn*float64(h+1)+phase[h]))
			}
		}
	}
	// wander strays from a middle by about that share, over some seconds.
	wander := func(middle, share, seconds float64) func(float64) float64 {
		x, k := 0.0, 0.01/seconds
		return func(float64) float64 {
			x += -k*x + math.Sqrt(2*k)*rng.NormFloat64()
			return middle * (1 + share*x)
		}
	}
	always := func(l float64) func(float64) float64 { return func(float64) float64 { return l } }
	buzz(8, wander(60, 0.0002, 30), always(0.1))
	for range 2 {
		buzz(5, wander(50+130*rng.Float64(), 0.002, 20), always(0.05+0.1*rng.Float64()))
	}
	on := 400 * rng.Float64()
	buzz(6, wander(58.5, 0.001, 60), func(t float64) float64 {
		if math.Mod(t+on, 700) < 300 {
			return 0.15
		}
		return 0
	})
	voice, talking, until := 100+110*rng.Float64(), false, 0.0
	say, syllable := wander(voice, 0.12, 0.3), wander(1, 0.8, 0.12)
	buzz(12, say, func(t float64) float64 {
		if t >= until {
			talking = !talking
			until = t + 2 + 5*rng.Float64()
			if !talking {
				until += 8 * rng.Float64()
			}
		}
		if !talking {
			return 0
		}
		return 0.3 * max(0, syllable(t))
	})
}
