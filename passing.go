package main

import (
	"math"
	"slices"

	"geoguesser/internal/flights"
	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

const (
	passes     = 8000.0 // metres within which an aircraft counts as having passed
	mostPasses = 7      // shown
)

// pass is an aircraft that came by the spot of a recording.
type pass struct {
	hex        uint32
	name, kind string
	sort       flights.Kind
	when       float64 // seconds into the recording that its nearest moment was heard
	near       float64 // metres
	score      float64
}

func planesOf(tracks []flights.Track) []plane {
	var out []plane
	for _, t := range tracks {
		out = append(out, plane{t, t.Meta.Kind(), sound.MapPaths(t.Points)})
	}
	return out
}

// passing lists the aircraft that came by a spot during a recording, nearest
// first, with how well the recording matches what each should have sounded like.
func passing(planes []plane, at geo.LatLon, terrain *geo.Terrain, air *sound.Air, hum, tone *sound.Ridges) []pass {
	var out []pass
	for _, p := range planes {
		if !slices.ContainsFunc(p.paths, func(route sound.MapPath) bool { return route.Near(at, passes+1) }) {
			continue
		}
		f, ok := fitPlane(p, at, terrain, air, hum, tone)
		if !ok {
			continue
		}
		near, when := math.Inf(1), 0
		for i, h := range f.heard {
			if h.OK && h.Distance < near {
				near, when = h.Distance, i
			}
		}
		if near <= passes {
			out = append(out, pass{p.track.Hex, p.track.Name(), p.track.Meta.Type, p.kind, float64(when) * sound.FrameHop, near, f.score})
		}
	}
	slices.SortFunc(out, func(a, b pass) int { return cmpFloat(a.near, b.near) })
	return out[:min(len(out), mostPasses)]
}
