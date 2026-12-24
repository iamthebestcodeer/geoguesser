package weather

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// World is the weather anywhere, asked for as it is needed. What is sent are
// whole degrees around the places a search comes down to, wrong ones for the most
// part.
type World struct {
	ctx      context.Context
	from, to time.Time
	mu       sync.Mutex
	cells    map[[2]int]*area
	fails    int
}

type area struct {
	once sync.Once
	w    *Weather // nil if it could not be had
}

func NewWorld(ctx context.Context, from, to time.Time) *World {
	return &World{ctx: ctx, from: from, to: to, cells: map[[2]int]*area{}}
}

// Air is like Weather.Air, but may take a while.
func (w *World) Air(at geo.LatLon, t float64) *sound.Air {
	k := [2]int{int(math.Floor(at.Lat)), int(math.Floor(at.Lon))}
	w.mu.Lock()
	c := w.cells[k]
	if c == nil {
		c = &area{}
		w.cells[k] = c
	}
	skip := w.fails >= 4 // the service is down: go on without
	w.mu.Unlock()
	c.once.Do(func() {
		if skip {
			return
		}
		var lats, lons []string
		for _, d := range [][2]int{{0, 0}, {0, 1}, {1, 0}, {1, 1}} {
			lon := k[1] + d[1]
			if lon > 180 {
				lon -= 360
			}
			lats, lons = append(lats, fmt.Sprint(min(k[0]+d[0], 90))), append(lons, fmt.Sprint(lon))
		}
		var err error
		for range 2 {
			if c.w, err = fetch(w.ctx, lats, lons, w.from, w.to); err == nil {
				return
			}
		}
		w.mu.Lock()
		w.fails++
		w.mu.Unlock()
	})
	return c.w.Air(at, t)
}

// Missing tells whether some of it could not be had.
func (w *World) Missing() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fails > 0
}

// Known is what is known without asking for more.
func (w *World) Known(at geo.LatLon) *Weather {
	w.mu.Lock()
	defer w.mu.Unlock()
	if c := w.cells[[2]int{int(math.Floor(at.Lat)), int(math.Floor(at.Lon))}]; c != nil {
		return c.w
	}
	return nil
}
