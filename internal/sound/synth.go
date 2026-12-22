package sound

import (
	"math"
	"math/rand/v2"
	"runtime"
)

// workers is at most four, to leave the rest of the computer alone.
var workers = min(4, max(1, runtime.GOMAXPROCS(0)-1))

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
	out := make([]float32, n)
	for i, v := range mix {
		out[i] = float32(v / peak * 0.8)
	}
	return Clip{Start: start, Rate: SynthRate, Samples: out}
}
