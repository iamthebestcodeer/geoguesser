package geo

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	srcSide  = 3601 // samples along a one-degree source tile, one arc second apart
	thin     = 3    // keep every third: about 90 m
	tileSide = (srcSide-1)/thin + 1
)

// Terrain is ground elevation over the region.
type Terrain struct {
	tiles map[[2]int][]int16 // by south and west degree
	world *world             // for the rest of the world; nil without
}

// FlatTerrain is sea level everywhere, for tests.
func FlatTerrain() *Terrain { return &Terrain{} }

// LoadTerrain reads the region's elevation from dir, downloading what is
// missing (about 30 MB, once) from the public Terrain Tiles data set.
func LoadTerrain(ctx context.Context, dir string) (*Terrain, error) {
	dir = filepath.Join(dir, "terrain")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	t := &Terrain{tiles: map[[2]int][]int16{}, world: newWorld(dir)}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		first error
		slots = make(chan struct{}, 4)
	)
	for lat := int(math.Floor(Region.South)); float64(lat) < Region.North; lat++ {
		for lon := int(math.Floor(Region.West)); float64(lon) < Region.East; lon++ {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				d, err := loadTile(ctx, dir, lat, lon)
				mu.Lock()
				defer mu.Unlock()
				if err != nil && first == nil {
					first = fmt.Errorf("terrain %d,%d: %w", lat, lon, err)
				}
				t.tiles[[2]int{lat, lon}] = d
			})
		}
	}
	wg.Wait()
	return t, first
}

func loadTile(ctx context.Context, dir string, lat, lon int) ([]int16, error) {
	name := fmt.Sprintf("N%02dW%03d", lat, -lon)
	path := filepath.Join(dir, name+".dem")
	out := make([]int16, tileSide*tileSide)
	if raw, err := os.ReadFile(path); err == nil && len(raw) == len(out)*2 {
		for i := range out {
			out[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
		}
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	url := fmt.Sprintf("https://s3.amazonaws.com/elevation-tiles-prod/skadi/N%02d/%s.hgt.gz", lat, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: %s", res.Status)
	}
	z, err := gzip.NewReader(res.Body)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(z, 1<<20)
	row := make([]byte, srcSide*2)
	raw := make([]byte, 0, len(out)*2)
	for y := range srcSide {
		if _, err := io.ReadFull(r, row); err != nil {
			return nil, err
		}
		if y%thin != 0 {
			continue
		}
		for x := range tileSide {
			v := int16(binary.BigEndian.Uint16(row[x*thin*2:]))
			if v < -400 { // a hole in the data
				v = 0
			}
			out[y/thin*tileSide+x] = v
			raw = binary.LittleEndian.AppendUint16(raw, uint16(v))
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return nil, err
	}
	return out, os.Rename(tmp, path)
}

// Elevation is the ground's height above sea level in metres. Outside the region
// it is only good where Load was called.
func (t *Terrain) Elevation(p LatLon) float64 {
	lat, lon := math.Floor(p.Lat), math.Floor(p.Lon)
	d := t.tiles[[2]int{int(lat), int(lon)}]
	if d == nil {
		return t.world.elevation(p)
	}
	x := (p.Lon - lon) * (tileSide - 1)
	y := (1 - (p.Lat - lat)) * (tileSide - 1) // rows run from north to south
	x0, y0 := min(int(x), tileSide-2), min(int(y), tileSide-2)
	fx, fy := x-float64(x0), y-float64(y0)
	at := func(x, y int) float64 { return float64(d[y*tileSide+x]) }
	return (at(x0, y0)*(1-fx)+at(x0+1, y0)*fx)*(1-fy) + (at(x0, y0+1)*(1-fx)+at(x0+1, y0+1)*fx)*fy
}
