package geo

import (
	"context"
	"fmt"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	roughZoom = 5  // about 4 km to a sample
	closeZoom = 10 // about 120 m
	side      = 256
)

// world is the ground anywhere, from the same data set cut like web maps, got as
// it is needed.
type world struct {
	dir   string
	mu    sync.Mutex
	tiles map[[3]int]*tile
	slots chan struct{}
}

type tile struct {
	once sync.Once
	mu   sync.Mutex
	d    []int16 // nil until it is here, or if it cannot be had
}

func (t *tile) have() []int16 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.d
}

func newWorld(dir string) *world {
	return &world{dir: dir, tiles: map[[3]int]*tile{}, slots: make(chan struct{}, 12)}
}

func (w *world) find(z int, p LatLon) (k [3]int, fx, fy float64) {
	x, y := Mercator(LatLon{min(max(p.Lat, -85), 85), p.Lon})
	n := float64(int(1) << z)
	x, y = (x-math.Floor(x))*n, min(max(y, 0), 1-1e-9)*n
	return [3]int{z, min(int(x), 1<<z-1), int(y)}, (x - math.Floor(x)) * side, (y - math.Floor(y)) * side
}

func (w *world) tile(k [3]int) *tile {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.tiles[k]
	if t == nil {
		t = &tile{}
		w.tiles[k] = t
	}
	return t
}

// load waits for a tile.
func (w *world) load(ctx context.Context, k [3]int) []int16 {
	t := w.tile(k)
	t.once.Do(func() {
		w.slots <- struct{}{}
		defer func() { <-w.slots }()
		for try := range 3 {
			d, err := w.fetch(ctx, k)
			if err == nil {
				t.mu.Lock()
				t.d = d
				t.mu.Unlock()
				return
			}
			if ctx.Err() != nil {
				return
			}
			time.Sleep(time.Duration(try) * 300 * time.Millisecond)
		}
	})
	return t.have()
}

func (w *world) fetch(ctx context.Context, k [3]int) ([]int16, error) {
	path := filepath.Join(w.dir, fmt.Sprintf("%d-%d-%d.png", k[0], k[1], k[2]))
	f, err := os.Open(path)
	if err != nil {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("https://s3.amazonaws.com/elevation-tiles-prod/terrarium/%d/%d/%d.png", k[0], k[1], k[2]), nil)
		if err != nil {
			return nil, err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("terrain: %s", res.Status)
		}
		if f, err = os.CreateTemp(w.dir, "new-*"); err != nil {
			return nil, err
		}
		defer os.Remove(f.Name()) // fails once renamed
		if _, err := io.Copy(f, res.Body); err != nil {
			f.Close()
			return nil, err
		}
		if err := os.Rename(f.Name(), path); err != nil {
			f.Close()
			return nil, err
		}
		f.Seek(0, io.SeekStart)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	out := make([]int16, side*side)
	for y := range side {
		for x := range side {
			r, g, b, _ := img.At(x, y).RGBA()
			// The sea floor counts as sea level.
			out[y*side+x] = int16(max(0, float64(r>>8)*256+float64(g>>8)+float64(b>>8)/256-32768))
		}
	}
	return out, nil
}

func sample(d []int16, x, y float64) float64 {
	x, y = min(max(x-0.5, 0), side-1.001), min(max(y-0.5, 0), side-1.001)
	x0, y0 := int(x), int(y)
	fx, fy := x-float64(x0), y-float64(y0)
	at := func(x, y int) float64 { return float64(d[y*side+x]) }
	return (at(x0, y0)*(1-fx)+at(x0+1, y0)*fx)*(1-fy) + (at(x0, y0+1)*(1-fx)+at(x0+1, y0+1)*fx)*fy
}

// elevation is the best there is without waiting.
func (w *world) elevation(p LatLon) float64 {
	if w == nil {
		return 0
	}
	for _, z := range []int{closeZoom, roughZoom} {
		k, x, y := w.find(z, p)
		if d := w.tile(k).have(); d != nil {
			return sample(d, x, y)
		}
	}
	return 0
}

// Load gets the ground within a few kilometres of a place, and waits for it.
func (t *Terrain) Load(ctx context.Context, p LatLon) {
	if t.world == nil || t.tiles[[2]int{int(math.Floor(p.Lat)), int(math.Floor(p.Lon))}] != nil {
		return
	}
	f := NewFrame(p)
	for _, dx := range []float64{-3000, 3000} {
		for _, dy := range []float64{-3000, 3000} {
			k, _, _ := t.world.find(closeZoom, f.LatLon(dx, dy))
			t.world.load(ctx, k)
		}
	}
}

// Rough is the ground's height to within a few kilometres, anywhere. It may have
// to be waited for once.
func (t *Terrain) Rough(p LatLon) float64 {
	if d := t.tiles[[2]int{int(math.Floor(p.Lat)), int(math.Floor(p.Lon))}]; d != nil {
		return t.Elevation(p)
	}
	if t.world == nil {
		return 0
	}
	k, x, y := t.world.find(roughZoom, p)
	d := t.world.load(context.Background(), k)
	if d == nil {
		return 0
	}
	return sample(d, x, y)
}
