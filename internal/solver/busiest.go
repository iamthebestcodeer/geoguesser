package solver

import (
	"context"
	"math"
	"slices"

	"geoguesser/internal/sound"
)

const (
	listened = 900.0 // seconds of a long recording measured at a time
	overlap  = 60.0  // and again with the next, for what passes just then
)

// Busiest is how many seconds into a clip the stretch of a length begins in which
// passing aircraft are clearest, by their sound alone. ok is false if none stand out.
func Busiest(ctx context.Context, clip sound.Clip, length float64, progress func(float64)) (from float64, ok bool, err error) {
	whole := clip.Duration()
	// Fewer kinds of passes than a search tries: it only has to tell where they are.
	humV, humD := steps(28, 190, 1.3), steps(200, 8000, 1.6)
	toneV, toneD := steps(60, 260, 1.3), steps(400, 8000, 1.6)
	type heard struct {
		vote
		at float64 // the clip's
	}
	var all []heard
	for t := 0.0; t < whole; t += listened {
		part := clip
		part.Samples = clip.Samples[int(t*float64(clip.Rate)):min(len(clip.Samples), int((t+listened+overlap)*float64(clip.Rate)))]
		spec := sound.Analyze(part)
		if len(spec.Frames) == 0 {
			break
		}
		for _, l := range []struct {
			band *sound.Band
			v, d []float64
			tone bool
		}{{sound.Hum, humV, humD, false}, {sound.Tone, toneV, toneD, true}} {
			found, usual := passes(ctx, spec.Ridge(l.band, 4).Thin(), l.v, l.d, perHum, func(float64) {})
			if ctx.Err() != nil {
				return 0, false, ctx.Err()
			}
			for _, p := range slices.Concat(found...) {
				if s := p.score - usual; s >= leastVote {
					all = append(all, heard{vote{at: float32(t + p.at), pitch: float32(p.pitch), tone: l.tone, score: s}, t + p.at})
				}
			}
		}
		progress(min(1, (t+listened)/whole))
	}
	// Each line in the sound counts once.
	slices.SortFunc(all, func(a, b heard) int { return cmp(float64(b.score), float64(a.score)) })
	var lines []heard
	for _, h := range all {
		if !slices.ContainsFunc(lines, func(o heard) bool { return h.same(o.vote) }) {
			lines = append(lines, h)
		}
	}
	best := 0.0
	const step = 60.0
	for t := 0.0; t == 0 || t+length <= whole+step; t += step {
		start := max(0, min(t, whole-length))
		sum := 0.0
		for _, h := range lines {
			if in := min(h.at-start, start+length-h.at); in > 0 {
				// One clear pass says more than many faint ones, as in a ballot. Near an
				// edge, part of it is cut off.
				sum += float64(h.score*h.score) * math.Min(1, 0.1+in/150)
			}
		}
		if sum > best*1.001 {
			best, from = sum, start
		}
	}
	return from, best > 0, nil
}
