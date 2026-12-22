package flights

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"geoguesser/internal/geo"
)

const (
	// adsb.fi allows one request a second for personal, non-commercial use.
	pollEvery = 3 * time.Second
	userAgent = "geoguesser-desktop/0.1"

	knots = 0.514444
	feet  = 0.3048
	// geoid is how far sea level lies below the GPS ellipsoid around New York.
	geoid = 33.0
)

type aircraft struct {
	Hex      string          `json:"hex"`
	Type     string          `json:"t"`
	Category string          `json:"category"`
	Flight   string          `json:"flight"`
	Lat      *float64        `json:"lat"`
	Lon      *float64        `json:"lon"`
	AltBaro  json.RawMessage `json:"alt_baro"` // feet, or "ground"
	AltGeom  *float64        `json:"alt_geom"`
	GS       *float64        `json:"gs"`
	Track    *float64        `json:"track"`
	BaroRate *float64        `json:"baro_rate"`
	GeomRate *float64        `json:"geom_rate"`
	SeenPos  float64         `json:"seen_pos"`
}

type response struct {
	Now      float64    `json:"now"`
	AC       []aircraft `json:"ac"`
	Aircraft []aircraft `json:"aircraft"`
}

// Status is what the collector last did.
type Status struct {
	At       time.Time
	Aircraft int
	Err      error
	// Reading is set when another process collects and this one reads along.
	Reading bool
}

// Collect keeps the store up to date until ctx ends. Only one process per data
// directory polls the feed: any other follows the files it writes.
func Collect(ctx context.Context, s *Store, report func(Status)) error {
	lock, err := os.OpenFile(filepath.Join(s.dir, "collector.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	client := &http.Client{Timeout: 20 * time.Second}
	locked := false
	wait := time.Duration(0)
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		if !locked {
			if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
				report(Status{At: time.Now(), Err: s.Refresh(time.Now()), Reading: true})
				wait = pollEvery
				continue
			}
			locked = true
			if err := s.Refresh(time.Now()); err != nil {
				return err
			}
		}
		began := time.Now()
		batch, err := poll(ctx, client)
		if err == nil {
			if err := s.Add(time.Now(), batch); err != nil {
				return err // the disk: retrying will not help
			}
			fails = 0
		} else if ctx.Err() == nil {
			fails++
		}
		report(Status{At: time.Now(), Aircraft: len(batch), Err: err})
		every := pollEvery << min(fails, 5) // back off while the feed fails
		wait = max(0, every-time.Since(began))
	}
}

func poll(ctx context.Context, client *http.Client) ([]Sighting, error) {
	c := geo.Region.Center()
	url := fmt.Sprintf("https://opendata.adsb.fi/api/v3/lat/%.3f/lon/%.3f/dist/%d", c.Lat, c.Lon, 135)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("flight feed: %s", res.Status)
	}
	var r response
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("flight feed: %w", err)
	}
	if r.Now == 0 {
		return nil, errors.New("flight feed: no timestamp")
	}
	return sightings(r), nil
}

func sightings(r response) []Sighting {
	now := r.Now
	if now > 1e11 {
		now /= 1000
	}
	list := r.AC
	if list == nil {
		list = r.Aircraft
	}
	// Barometric altitude assumes standard pressure. Aircraft reporting both
	// tell how far that is off today, for those that report only it.
	var offs []float64
	for _, a := range list {
		if b, ok := baro(a); ok && a.AltGeom != nil && b < 10000 {
			offs = append(offs, *a.AltGeom-b)
		}
	}
	off := 0.0
	if len(offs) > 0 {
		sort.Float64s(offs)
		off = offs[len(offs)/2]
	}
	var out []Sighting
	for _, a := range list {
		if a.Lat == nil || a.Lon == nil || a.GS == nil || a.Track == nil || a.SeenPos > 15 {
			continue
		}
		b, ok := baro(a)
		if !ok {
			continue // on the ground, or no altitude
		}
		alt := b + off
		if a.AltGeom != nil {
			alt = *a.AltGeom
		}
		hex, err := strconv.ParseUint(strings.TrimPrefix(a.Hex, "~"), 16, 32)
		if err != nil {
			continue
		}
		rate := 0.0
		if a.GeomRate != nil {
			rate = *a.GeomRate
		} else if a.BaroRate != nil {
			rate = *a.BaroRate
		}
		sin, cos := math.Sincos(*a.Track * math.Pi / 180)
		v := *a.GS * knots
		out = append(out, Sighting{
			Hex:  uint32(hex),
			Meta: Meta{a.Type, a.Category, strings.TrimSpace(a.Flight)},
			Point: Point{
				T: now - a.SeenPos, Lat: *a.Lat, Lon: *a.Lon, Alt: float32(alt*feet + geoid),
				VE: float32(v * sin), VN: float32(v * cos), VU: float32(rate * feet / 60),
			},
		})
	}
	return out
}

func baro(a aircraft) (float64, bool) {
	v, err := strconv.ParseFloat(string(a.AltBaro), 64)
	return v, err == nil
}
