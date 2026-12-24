package flights

import (
	"bytes"
	"compress/gzip"
	"math"
	"path/filepath"
	"reflect"
	"testing"

	"geoguesser/internal/geo"
)

func TestParseTrace(t *testing.T) {
	const text = `{"icao":"a1b2c3","r":"N1","t":"C172","desc":"x [1]","timestamp":1000.0,"trace":[
[0.0,40.70,-74.00,1000,100.0,90.0,0,600,{"flight":"N1 [x]  ","category":"A1"},"adsb_icao",1100,600,null,null],
[5.0,95.00,-74.00,1000,100.0,90.0,0,0,null,"adsb_icao",1100,0,null,null],
[10.0,40.70,-73.99,"ground",10.0,90.0,0,0,null,"adsb_icao",null,null,null,null],
[15.0,40.70,-73.98,1000,100.0,90.0,0,0,null,"adsb_icao",null,null,null,null],
[20.0,40.70,-73.97,1000,100.0,90.0,0,0,null,"adsb_icao",1120,0,null,null]],"more":[1]}`
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write([]byte(text))
	w.Close()
	got, ok := parseTrace(z.Bytes(), keep{box: geo.World})
	if !ok || got.Hex != 0xa1b2c3 || got.Meta != (Meta{"C172", "A1", "N1 [x]"}) || len(got.Points) != 3 {
		t.Fatalf("got %+v, %v", got, ok)
	}
	if some, ok := parseTrace(z.Bytes(), keep{box: geo.World, world: true, from: 1000, to: 1016}); ok {
		t.Errorf("two points within the time are too few, got %v", some.Points)
	}
	tracks := settle([]traced{got})
	p := tracks[0].Points
	if p[0].T != 1000 || p[1].T != 1015 || math.Abs(float64(p[0].VE)-51.4444) > 0.01 || math.Abs(float64(p[0].VU)-3.048) > 0.01 {
		t.Errorf("points %+v", p)
	}
	// 1000 ft by pressure, and this aircraft's GPS says 120 ft more.
	if want := 1120*feet + geoid; math.Abs(float64(p[1].Alt)-want) > 2 {
		t.Errorf("altitude %.1f, want %.1f", p[1].Alt, want)
	}
	name := filepath.Join(t.TempDir(), "x", "day.flights")
	if err := writeDay(name, tracks); err != nil {
		t.Fatal(err)
	}
	back, err := readDay(name)
	if err != nil || len(back) != 1 || back[0].Meta != tracks[0].Meta || len(back[0].Points) != 3 || !reflect.DeepEqual(back[0].Points[1].Alt, p[1].Alt) {
		t.Errorf("read back %+v, %v", back, err)
	}
	if _, ok := parseTrace([]byte(`{"icao":"a","timestamp":1,"trace":[]}`), keep{box: geo.World}); ok {
		t.Error("an empty trace was kept")
	}
}

func TestIsolatedGapEndpoints(t *testing.T) {
	tracks := []Track{
		{Hex: 1, Points: []Point{{T: 0}, {T: 2}, {T: 130}, {T: 135}}},
		{Hex: 2, Points: []Point{{T: 0}, {T: 400}}},
		{Hex: 3, Points: []Point{{T: 19}, {T: 20}, {T: 28}, {T: 31}}},
	}
	got := cutTracks(tracks, 20, 30, true)
	if len(got) != 2 || got[0].Hex != 1 || !reflect.DeepEqual(got[0].Points, tracks[0].Points[1:3]) || !reflect.DeepEqual(got[1].Points, tracks[2].Points[1:3]) {
		t.Fatalf("unexpected endpoints %v", got)
	}
	if strict := within(tracks, 20, 30); len(strict) != 1 || strict[0].Hex != 3 {
		t.Fatalf("unexpected strict selection %v", strict)
	}
}
