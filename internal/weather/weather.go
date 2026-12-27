// Package weather fetches the temperature, wind and humidity aloft, which
// sound is carried by, from Open-Meteo.
package weather

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

// Weather is hourly soundings at points across the region.
type Weather struct {
	points []station
}

type station struct {
	at    geo.LatLon
	start int64           // unix time of the first hour
	hours [][]sound.Layer // each with the same heights' worth of layers
}

var pressures = []int{1000, 975, 950, 925, 900, 850, 800, 700, 600, 500, 400}

// Fetch gets the weather around the region from one day to another. Only the
// region's own corners and middle are sent, never where anyone is.
func Fetch(ctx context.Context, from, to time.Time) (*Weather, error) {
	return FetchRegional(ctx, "", from, to)
}

// FetchRegional can reuse the last completed historical request. Recent
// forecasts keep changing, so they always go to the service.
func FetchRegional(ctx context.Context, dir string, from, to time.Time) (*Weather, error) {
	if time.Since(to) < 7*24*time.Hour {
		dir = ""
	}
	var lats, lons []string
	b := geo.Region
	for i := range 3 {
		for j := range 3 {
			lats = append(lats, fmt.Sprintf("%.2f", b.South+(b.North-b.South)*float64(i)/2))
			lons = append(lons, fmt.Sprintf("%.2f", b.West+(b.East-b.West)*float64(j)/2))
		}
	}
	// The first request for an old day can time out while the service loads it.
	var w *Weather
	var err error
	for range 5 {
		if w, err = request(ctx, lats, lons, from, to, dir); err == nil || ctx.Err() != nil {
			break
		}
	}
	return w, err
}

func fetch(ctx context.Context, lats, lons []string, from, to time.Time) (*Weather, error) {
	return request(ctx, lats, lons, from, to, "")
}

func request(ctx context.Context, lats, lons []string, from, to time.Time, dir string) (*Weather, error) {
	vars := []string{"temperature_2m", "wind_speed_10m", "wind_direction_10m", "relative_humidity_2m"}
	for _, p := range pressures {
		for _, v := range []string{"temperature", "wind_speed", "wind_direction", "geopotential_height", "relative_humidity"} {
			vars = append(vars, fmt.Sprintf("%s_%dhPa", v, p))
		}
	}
	host := "https://api.open-meteo.com/v1/forecast"
	if time.Since(from) > 60*24*time.Hour {
		host = "https://historical-forecast-api.open-meteo.com/v1/forecast"
	}
	q := url.Values{
		"latitude": {strings.Join(lats, ",")}, "longitude": {strings.Join(lons, ",")},
		"start_date": {from.UTC().Format(time.DateOnly)}, "end_date": {to.UTC().Format(time.DateOnly)},
		"hourly": {strings.Join(vars, ",")}, "wind_speed_unit": {"ms"}, "timeformat": {"unixtime"},
		"cell_selection": {"nearest"},
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, host+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if data := readForecast(dir, req.URL.String()); data != nil {
		if w, err := decode(bytes.NewReader(data), from); err == nil {
			return w, nil
		}
	}
	req.Header.Set("User-Agent", "geoguesser-desktop/0.1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("weather: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("weather: %s", res.Status)
	}
	if dir == "" {
		return decode(res.Body, from)
	}
	var data bytes.Buffer
	w, err := decode(io.TeeReader(res.Body, &data), from)
	if err == nil && ctx.Err() == nil && len(w.points) == len(lats) && w.complete() {
		saveForecast(dir, req.URL.String(), data.Bytes())
	}
	return w, err
}

// A partial response may help the current solve, but should not make
// missing data persist across future attempts.
func (w *Weather) complete() bool {
	for _, station := range w.points {
		for _, layers := range station.hours {
			if len(layers) == 0 {
				return false
			}
		}
	}
	return true
}

func decode(body io.Reader, from time.Time) (*Weather, error) {
	var raw []struct {
		Latitude, Longitude, Elevation float64
		Hourly                         map[string][]*float64
	}
	if err := json.NewDecoder(body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("weather: %w", err)
	}
	w := &Weather{}
	for _, r := range raw {
		hours := r.Hourly["time"]
		if len(hours) == 0 || hours[0] == nil {
			continue
		}
		s := station{at: geo.LatLon{Lat: r.Latitude, Lon: r.Longitude}, start: int64(*hours[0])}
		for i := range hours {
			get := func(name string) float64 {
				if v := r.Hourly[name]; i < len(v) && v[i] != nil {
					return *v[i]
				}
				return math.NaN()
			}
			var layers []sound.Layer
			add := func(height, temp, speed, dir, humidity float64) {
				sin, cos := math.Sincos(dir * math.Pi / 180) // where it blows from
				l := sound.Layer{Height: height, Temperature: temp, WindE: -speed * sin, WindN: -speed * cos}
				if !math.IsNaN(humidity) { // counts for little, so not worth losing the layer
					l.Humidity = humidity / 100
				}
				if !math.IsNaN(l.Height + l.Temperature + l.WindE + l.WindN) {
					layers = append(layers, l)
				}
			}
			ground := r.Elevation + 10
			add(ground, get("temperature_2m"), get("wind_speed_10m"), get("wind_direction_10m"), get("relative_humidity_2m"))
			for _, p := range pressures {
				if h := get(fmt.Sprintf("geopotential_height_%dhPa", p)); h > ground+30 {
					add(h, get(fmt.Sprintf("temperature_%dhPa", p)), get(fmt.Sprintf("wind_speed_%dhPa", p)), get(fmt.Sprintf("wind_direction_%dhPa", p)), get(fmt.Sprintf("relative_humidity_%dhPa", p)))
				}
			}
			s.hours = append(s.hours, layers)
		}
		w.points = append(w.points, s)
	}
	if len(w.points) == 0 {
		return nil, fmt.Errorf("weather: nothing for %s", from.Format(time.DateOnly))
	}
	return w, nil
}

// Layers is the air over a place at a unix time, from the hour's soundings
// around it, the nearer ones counting more. It is nil when that is not known.
func (w *Weather) Layers(at geo.LatLon, t float64) []sound.Layer {
	if w == nil {
		return nil
	}
	const step = 250.0
	const levels = 33 // up to 8 km
	sum := make([]sound.Layer, levels)
	total := 0.0
	for _, s := range w.points {
		h := (t - float64(s.start)) / 3600
		i := int(math.Floor(h))
		if i < 0 || i+1 >= len(s.hours) || len(s.hours[i]) == 0 || len(s.hours[i+1]) == 0 {
			continue
		}
		d := geo.Distance(at, s.at)/1000 + 5
		k := 1 / (d * d)
		total += k
		f := h - float64(i)
		for n := range sum {
			z := float64(n) * step
			for _, p := range [...]struct {
				layers []sound.Layer
				k      float64
			}{{s.hours[i], k * (1 - f)}, {s.hours[i+1], k * f}} {
				l := level(p.layers, z)
				sum[n].Temperature += l.Temperature * p.k
				sum[n].WindE += l.WindE * p.k
				sum[n].WindN += l.WindN * p.k
				sum[n].Humidity += l.Humidity * p.k
			}
		}
	}
	if total == 0 {
		return nil
	}
	for n := range sum {
		sum[n].Height = float64(n) * step
		sum[n].Temperature /= total
		sum[n].WindE /= total
		sum[n].WindN /= total
		sum[n].Humidity /= total
	}
	return sum
}

// Air is the air over a place at a unix time, or the usual air of the season
// where the weather is not known.
func (w *Weather) Air(at geo.LatLon, t float64) *sound.Air {
	if l := w.Layers(at, t); l != nil {
		return sound.NewAir(l)
	}
	return sound.UsualAir(time.Unix(int64(t), 0))
}

func level(l []sound.Layer, z float64) sound.Layer {
	i := 0
	for i < len(l) && l[i].Height < z {
		i++
	}
	if i == 0 {
		return l[0]
	}
	if i == len(l) {
		top := l[i-1]
		top.Temperature -= 0.0065 * (z - top.Height)
		return top
	}
	a, b := l[i-1], l[i]
	f := (z - a.Height) / (b.Height - a.Height)
	m := func(x, y float64) float64 { return x + (y-x)*f }
	return sound.Layer{Height: z, Temperature: m(a.Temperature, b.Temperature), WindE: m(a.WindE, b.WindE), WindN: m(a.WindN, b.WindN), Humidity: m(a.Humidity, b.Humidity)}
}
