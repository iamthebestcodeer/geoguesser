package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

type tileKey struct{ z, x, y int }

// tiles fetches OpenStreetMap tiles as they come into view and keeps them on
// disk, as its tile policy asks: only what is looked at, two at a time.
type tiles struct {
	dir    string
	loaded func() // called off the UI thread when a tile arrives

	mu      sync.Mutex
	have    map[tileKey]*ui.Bitmap
	pending map[tileKey]bool
	failed  map[tileKey]time.Time
	queue   []tileKey
	wake    chan struct{}
}

const (
	maxTiles = 600
	tileLife = 30 * 24 * time.Hour
)

func newTiles(dir string, loaded func()) *tiles {
	t := &tiles{
		dir: filepath.Join(dir, "tiles"), loaded: loaded,
		have: map[tileKey]*ui.Bitmap{}, pending: map[tileKey]bool{}, failed: map[tileKey]time.Time{},
		wake: make(chan struct{}, 2),
	}
	for range 2 {
		go t.work()
	}
	return t
}

// get returns the tile if it is loaded, and otherwise asks for it.
func (t *tiles) get(k tileKey, ask bool) *ui.Bitmap {
	t.mu.Lock()
	defer t.mu.Unlock()
	if b := t.have[k]; b != nil {
		return b
	}
	if !ask || t.pending[k] || time.Since(t.failed[k]) < 20*time.Second {
		return nil
	}
	t.pending[k] = true
	t.queue = append(t.queue, k)
	if len(t.queue) > 60 { // panned past
		delete(t.pending, t.queue[0])
		t.queue = t.queue[1:]
	}
	select {
	case t.wake <- struct{}{}:
	default:
	}
	return nil
}

func (t *tiles) work() {
	client := &http.Client{Timeout: 20 * time.Second}
	for range t.wake {
		for {
			t.mu.Lock()
			n := len(t.queue)
			if n == 0 {
				t.mu.Unlock()
				break
			}
			k := t.queue[n-1] // the newest is what is on screen
			t.queue = t.queue[:n-1]
			t.mu.Unlock()

			b, err := t.load(client, k)
			t.mu.Lock()
			delete(t.pending, k)
			if err != nil {
				t.failed[k] = time.Now()
			} else {
				if len(t.have) >= maxTiles {
					clear(t.have) // what is on screen comes back from disk
				}
				t.have[k] = b
			}
			t.mu.Unlock()
			t.loaded()
		}
	}
}

func (t *tiles) load(client *http.Client, k tileKey) (*ui.Bitmap, error) {
	path := filepath.Join(t.dir, fmt.Sprint(k.z), fmt.Sprint(k.x), fmt.Sprintf("%d.png", k.y))
	st, err := os.Stat(path)
	var raw []byte
	if err == nil && time.Since(st.ModTime()) < tileLife {
		raw, _ = os.ReadFile(path)
	}
	if raw == nil {
		if raw, err = fetchTile(client, k); err != nil {
			return nil, err
		}
		if os.MkdirAll(filepath.Dir(path), 0o755) == nil {
			os.WriteFile(path, raw, 0o644) // only a cache: the tile shows regardless
		}
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	return ui.NewBitmap(night(img)), nil
}

func fetchTile(client *http.Client, k tileKey) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("https://tile.openstreetmap.org/%d/%d/%d.png", k.z, k.x, k.y), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "geoguesser-desktop/0.1")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("map tile: %s", res.Status)
	}
	var b bytes.Buffer
	_, err = b.ReadFrom(http.MaxBytesReader(nil, res.Body, 4<<20))
	return b.Bytes(), err
}

// night turns a paper map into a dark one that aircraft stand out on: light
// becomes dark, and water, which is blue, darker still.
func night(in image.Image) *image.RGBA {
	r := in.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := range r.Dy() {
		for x := range r.Dx() {
			cr, cg, cb, _ := in.At(r.Min.X+x, r.Min.Y+y).RGBA()
			l := (0.3*float64(cr) + 0.59*float64(cg) + 0.11*float64(cb)) / 65535
			blue := max(0, float64(cb)-float64(cr)) / 65535
			v := min(1, (1-l)*1.15)
			out.SetRGBA(x, y, color.RGBA{
				uint8(max(0, 30+165*v-150*blue)),
				uint8(max(0, 36+165*v-110*blue)),
				uint8(max(0, 46+165*v-60*blue)), 255,
			})
		}
	}
	return out
}
