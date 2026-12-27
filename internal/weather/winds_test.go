package weather

import (
	"context"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"geoguesser/internal/geo"
	"geoguesser/internal/sound"
)

const windCSV = "station,valid,lon,lat,drct,sknt\n" +
	"A,2020-01-02 02:14,-74.1,40,359,10\n" +
	"A,2020-01-02 02:26,-74.1,40,180,50\n" +
	"B,2020-01-02 02:15,-73.9,40,1,10\n" +
	"C,2020-01-02 02:13,-74,40.2,180,30\n" +
	"D,2020-01-02 02:15,-74,40,M,3\n" +
	"E,2020-01-02 03:15,-74,40,90,10\n" +
	"F,2020-01-02 02:15,-78,40,90,10\n"

func TestObservedWind(t *testing.T) {
	at := geo.LatLon{Lat: 40, Lon: -74}
	when := float64(time.Date(2020, 1, 2, 2, 15, 0, 0, time.UTC).Unix())
	e, n, ok := observedWind([]byte(windCSV), at, when)
	if !ok || math.Abs(e) > .05 || math.Abs(n+5.14) > .1 {
		t.Fatalf("wind %f %f %v", e, n, ok)
	}
	for _, data := range []string{"bad response", strings.ReplaceAll(windCSV, "C,", "B,"), strings.ReplaceAll(windCSV, "180,30", "NaN,30")} {
		if _, _, ok := observedWind([]byte(data), at, when); ok {
			t.Fatal("accepted incomplete or invalid wind data")
		}
	}
}

func TestRegionalWindCacheAndFallback(t *testing.T) {
	at := geo.LatLon{Lat: 40, Lon: -74}
	day := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	when := float64(day.Unix() + 8100)
	layer := []sound.Layer{{Temperature: 20}, {Height: 3000, Temperature: 0}}
	w := &Weather{points: []station{{at: at, start: day.Unix(), hours: [][]sound.Layer{nil, nil, layer, layer}}}}
	old := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = old })
	calls := 0
	http.DefaultClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if q.Get("day1") != "2" || q.Get("day2") != "3" || q.Has("lat") || q.Has("lon") || q.Has("hour1") {
			t.Fatalf("unexpected request %s", r.URL)
		}
		code := 200
		if calls > 1 {
			code = 429
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(windCSV))}, nil
	})}
	dir := t.TempDir()
	for range 2 {
		if air := w.RegionalWind(context.Background(), dir, at, when); air == nil {
			t.Fatal("missing wind")
		}
	}
	if calls != 1 {
		t.Fatalf("%d requests", calls)
	}
	if w.RegionalWind(t.Context(), t.TempDir(), at, when) != nil {
		t.Fatal("accepted a failed request")
	}
}
