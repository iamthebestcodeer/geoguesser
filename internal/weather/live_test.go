package weather

import (
	"context"
	"os"
	"testing"
	"time"

	"geoguesser/internal/geo"
)

// TestLive asks the real service, so it only runs when told to.
func TestLive(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("set LIVE=1 to ask Open-Meteo")
	}
	for _, day := range []time.Time{time.Now(), time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)} {
		began := time.Now()
		w, err := Fetch(context.Background(), day, day.Add(3*time.Hour))
		if err != nil {
			t.Errorf("%s: %v (after %s)", day.Format(time.DateOnly), err, time.Since(began))
			continue
		}
		l := w.Layers(geo.LatLon{Lat: 40.8767, Lon: -73.5264}, float64(day.Unix()))
		if len(l) > 0 && l[0].Humidity == 0 {
			t.Error("no humidity")
		}
		if len(l) == 0 {
			t.Errorf("%s: no layers", day.Format(time.DateOnly))
			continue
		}
		t.Logf("%s in %s: %d points, ground %+v, 4 km %+v", day.Format(time.DateOnly), time.Since(began), len(w.points), l[0], l[16])
	}
}
