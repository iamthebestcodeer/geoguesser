package flights

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestStoreSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := Point{T: float64(now.Unix()) - 5, Lat: 40.7123456, Lon: -74.0123456, Alt: 512.5, VE: 60, VN: -3, VU: 1}
	m := Meta{"C172", "A1", "N123AB"}
	for i := range 3 { // the second repeats the first position
		q := p
		if i == 2 {
			q.T += 3
		}
		if err := s.Add(now, []Sighting{{0xabc123, m, q}, {1, Meta{}, Point{T: p.T, Alt: 11000}}}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Refresh(now); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Store{"reopened": again, "reading along": reader} {
		got := s.Between(p.T-1, p.T+10)
		if len(got) != 1 || got[0].Meta != m || len(got[0].Points) != 2 {
			t.Fatalf("%s: %+v", name, got)
		}
		q := got[0].Points[0]
		if math.Abs(q.Lat-p.Lat) > 1e-7 || math.Abs(q.Lon-p.Lon) > 1e-7 || math.Abs(q.T-p.T) > 1e-3 || q.Alt != p.Alt {
			t.Errorf("%s: %+v, want %+v", name, q, p)
		}
	}
}

func TestStoreForgetsAfterWindow(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-7 * time.Hour)
	add := func(at time.Time) {
		if err := s.Add(at, []Sighting{{1, Meta{}, Point{T: float64(at.Unix())}}}); err != nil {
			t.Fatal(err)
		}
	}
	add(old)
	add(time.Now())
	if from, _ := s.Span(); time.Since(from) > Window {
		t.Errorf("still holds %v", from)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(again.Between(0, math.Inf(1))[0].Points); n != 1 {
		t.Errorf("%d points on disk, want 1", n)
	}
}

func TestSightings(t *testing.T) {
	var r response
	err := json.Unmarshal([]byte(`{"now":1700000000500,"ac":[
		{"hex":"a1","t":"C172","flight":"N1 ","lat":40,"lon":-74,"alt_baro":1000,"alt_geom":1200,"gs":100,"track":90,"seen_pos":0.5},
		{"hex":"~a2","lat":40,"lon":-74,"alt_baro":1000,"gs":100,"track":0,"baro_rate":600,"seen_pos":1},
		{"hex":"a3","lat":40,"lon":-74,"alt_baro":"ground","gs":5,"track":0},
		{"hex":"a4","alt_baro":1000}]}`), &r)
	if err != nil {
		t.Fatal(err)
	}
	got := sightings(r)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	a, b := got[0], got[1]
	if a.Point.T != 1700000000 || math.Abs(float64(a.Point.VE)-51.4444) > 0.01 || a.Meta.Callsign != "N1" {
		t.Errorf("%+v", a)
	}
	// The second reports pressure altitude only, corrected by the first's 200 ft.
	if a.Point.Alt != b.Point.Alt || math.Abs(float64(b.Point.VU)-3.048) > 0.001 {
		t.Errorf("%+v", b)
	}
}

func TestKind(t *testing.T) {
	for m, want := range map[Meta]Kind{
		{Type: "C172"}: Propeller, {Type: "PC12"}: Propeller, {Type: "B38M"}: Jet, {Type: "R44"}: Helicopter,
		{Category: "A3"}: Jet, {Category: "A7"}: Helicopter, {Category: "A1"}: Unknown, {}: Unknown,
	} {
		if got := m.Kind(); got != want {
			t.Errorf("%+v is %v, want %v", m, got, want)
		}
	}
}
