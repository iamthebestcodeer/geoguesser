package weather

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func TestRegionalWeatherReuse(t *testing.T) {
	dir := t.TempDir()
	old := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = old })
	calls := 0
	http.DefaultClient = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		point := `{"latitude":40,"longitude":-74,"hourly":{"time":[1000,4600],"temperature_2m":[12,14],"wind_speed_10m":[1,2],"wind_direction_10m":[180,180]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[" + strings.Repeat(point+",", 8) + point + "]"))}, nil
	})}
	day := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	get := func(at time.Time, want int) *Weather {
		t.Helper()
		w, err := FetchRegional(t.Context(), dir, at, at.Add(time.Hour))
		if err != nil || calls != want {
			t.Fatalf("got %d requests, want %d, err %v", calls, want, err)
		}
		return w
	}
	first := get(day, 1)
	if !reflect.DeepEqual(first, get(day.Add(time.Hour), 1)) {
		t.Fatal("cached sounding changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := FetchRegional(ctx, dir, day, day.Add(time.Hour)); err != context.Canceled {
		t.Fatalf("cancel: %v", err)
	}
	name := filepath.Join(dir, forecastFile)
	past := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(name, past, past); err != nil {
		t.Fatal(err)
	}
	get(day, 2)
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte("broken"), 40)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	get(day, 3)
	get(day.AddDate(0, 0, 1), 4)
	get(time.Now(), 5)
	get(time.Now(), 6)
	get(day.AddDate(0, 0, 1), 6)
}
