package weather

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// RegionalWind supplements an archived forecast only for the final turn
// fit. Request a whole UTC day for the fixed desktop region. Neither a
// candidate location nor the time within the day goes to the archive.
func (w *Weather) RegionalWind(ctx context.Context, dir string, at geo.LatLon, t float64) *sound.Air {
	day := time.Unix(int64(t), 0).UTC().Truncate(24 * time.Hour)
	if w == nil || time.Since(day) < 48*time.Hour {
		return nil
	}
	layers := w.Layers(at, t)
	if len(layers) == 0 {
		return nil
	}
	next := day.Add(24 * time.Hour)
	const endpoint = "https://mesonet.agron.iastate.edu/cgi-bin/request/asos.py?" +
		"network=NY_ASOS&network=NJ_ASOS&network=CT_ASOS&network=PA_ASOS&network=DE_ASOS" +
		"&data=drct&data=sknt&year1=%d&month1=%d&day1=%d&year2=%d&month2=%d&day2=%d" +
		"&tz=Etc%%2FUTC&format=onlycomma&latlon=yes&elev=no&missing=M&trace=T&direct=no&report_type=3"
	url := fmt.Sprintf(endpoint, day.Year(), day.Month(), day.Day(), next.Year(), next.Month(), next.Day())
	// Reuse the bounded single-response cache separately from Open-Meteo.
	if dir != "" {
		dir = filepath.Join(dir, "wind")
	}
	data := readForecast(dir, url)
	if data == nil {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil
		}
		req.Header.Set("User-Agent", "geoguesser-desktop/0.1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil
		}
		data, err = io.ReadAll(io.LimitReader(res.Body, maxForecast+1))
		if err != nil || len(data) > maxForecast {
			return nil
		}
		if dir != "" && bytes.HasPrefix(data, []byte("station,valid,lon,lat,drct,sknt")) {
			if os.MkdirAll(dir, 0700) == nil {
				saveForecast(dir, url, data)
			}
		}
	}
	east, north, ok := observedWind(data, at, t)
	if !ok {
		return nil
	}
	// Preserve the forecast's vertical shear. A surface observation
	// constrains the mixed layer, not free air above it.
	de, dn := east-layers[0].WindE, north-layers[0].WindN
	for i, l := range layers {
		factor := min(1., max(0., 2-l.Height/1000))
		layers[i].WindE += factor * de
		layers[i].WindN += factor * dn
	}
	return sound.NewAir(layers)
}

type windReport struct {
	east, north, weight, age float64
}

// Use the closest hourly report per station and a distance-weighted
// geometric median. This resists a single conflicting coastal wind
// without averaging directions across the 360-degree boundary.
func observedWind(data []byte, at geo.LatLon, t float64) (float64, float64, bool) {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = 6
	index := map[string]int{}
	var reports []windReport
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, false
		}
		when, err := time.Parse("2006-01-02 15:04", row[1])
		age := math.Abs(float64(when.Unix()) - t)
		if err != nil || age > 1800 {
			continue
		}
		var v [4]float64
		valid := true
		for i, field := range row[2:] {
			v[i], err = strconv.ParseFloat(field, 64)
			if err != nil || math.IsNaN(v[i]) || math.IsInf(v[i], 0) {
				valid = false
				break
			}
		}
		if !valid || math.Abs(v[0]) > 180 || math.Abs(v[1]) > 90 || v[2] < 0 || v[2] > 360 || v[3] < 0 || v[3] > 150 {
			continue
		}
		d := geo.Distance(at, geo.LatLon{Lat: v[1], Lon: v[0]}) / 1000
		if d > 50 {
			continue
		}
		sin, cos := math.Sincos(v[2] * math.Pi / 180)
		speed := v[3] * 1852 / 3600
		obs := windReport{-speed * sin, -speed * cos, 1 / max(1, d*d), age}
		if i, ok := index[row[0]]; ok {
			if age < reports[i].age {
				reports[i] = obs
			}
		} else {
			index[row[0]] = len(reports)
			reports = append(reports, obs)
		}
	}
	if len(reports) < 3 {
		return 0, 0, false
	}
	var e, n float64
	// Start at the weighted mean and use Weiszfeld iterations.
	for i := range 13 {
		var x, y, total float64
		for _, p := range reports {
			w := p.weight
			if i > 0 {
				w /= max(.01, math.Hypot(e-p.east, n-p.north))
			}
			x += p.east * w
			y += p.north * w
			total += w
		}
		e, n = x/total, y/total
	}
	return e, n, true
}
