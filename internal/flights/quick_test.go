package flights

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"geoguesser/internal/geo"
)

const testDay = 1788825600 // 8 September 2026

// madeDay is an archive like the real ones, of aircraft flying straight at 100
// knots: who, in the order of the files, where each is at some second of the day, and
// the tar.
func madeDay(t *testing.T, heatsFirst bool) (who []uint32, where func(hex uint32, at float64) geo.LatLon, raw []byte) {
	rng := rand.New(rand.NewPCG(1, 2))
	// In every folder, in no order.
	for _, i := range rng.Perm(256) {
		for j := range 4 {
			who = append(who, uint32(0xa00000+j<<12+i))
		}
	}
	where = func(hex uint32, at float64) geo.LatLon {
		lat, lon := 39.5+float64(hex>>12&0xf)*0.3, -75.0+float64(hex&0xff)*0.01
		return geo.LatLon{Lat: lat, Lon: lon + (at-3600)*100*knots/111320/math.Cos(lat*math.Pi/180)}
	}
	reports := func(hex uint32) (out []float64) {
		for at := 3000 + float64(hex%7); at < 4200; at += 4 + float64(hex%5)*0.7 {
			out = append(out, at)
		}
		return out
	}
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	add := func(name string, body []byte) {
		if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o644, Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		w.Write(body)
	}
	zipped := func(b []byte) []byte {
		var z bytes.Buffer
		g := gzip.NewWriter(&z)
		g.Write(b)
		g.Close()
		return z.Bytes()
	}
	heats := func() {
		add("./heatmap/", nil)
		for _, slot := range []int{2, 1} {
			var h []byte
			put := func(v ...any) {
				for _, x := range v {
					h, _ = binary.Append(h, binary.LittleEndian, x)
				}
			}
			put(uint32(180), uint32(0), uint32(0), uint32(0)) // the index, more or less
			for k := range 180 {
				from := float64(slot*1800 + k*10)
				ms := uint64((testDay + from) * 1000)
				put(uint32(heatMark), uint32(ms>>32), uint32(ms), int16(10000), int16(0))
				for _, hex := range who {
					l := reports(hex)
					i, _ := slices.BinarySearch(l, from)
					if i == len(l) || l[i] >= from+10 {
						continue
					}
					if k%20 == 0 {
						put(hex, uint32(heatInfo+1200), []byte(fmt.Sprintf("N%-7x", hex)))
					}
					p := where(hex, l[i])
					put(hex, int32(math.Round(p.Lat*1e6)), int32(math.Round(p.Lon*1e6)), int16(80), int16(1000))
				}
			}
			add(fmt.Sprintf("./heatmap/%02d.bin.ttf", slot), zipped(h))
		}
	}
	add("./README.txt", []byte("made for a test"))
	if heatsFirst {
		heats()
	}
	add("./traces/", nil)
	for i, hex := range who {
		folder := fmt.Sprintf("./traces/%02x/", hex&0xff)
		if i%4 == 0 {
			add(folder, nil)
		}
		var s strings.Builder
		fmt.Fprintf(&s, `{"icao":"%06x","t":"C172","timestamp":%d,"trace":[`, hex, testDay)
		for k, at := range reports(hex) {
			p := where(hex, at)
			if k > 0 {
				s.WriteString(",")
			}
			// By GPS, 100 ft more than by pressure.
			fmt.Fprintf(&s, `[%.1f,%.6f,%.6f,2000,100.0,90.0,0,0,null,"adsb_icao",2100,0,null,null]`, at, p.Lat, p.Lon)
		}
		s.WriteString("]}")
		add(fmt.Sprintf("%strace_full_%06x.json", folder, hex), []byte(s.String()))
	}
	if !heatsFirst {
		heats()
	}
	w.Close()
	return who, where, b.Bytes()
}

// The rough tracks are near the true ones, and the exact ones are those.
func TestQuick(t *testing.T) {
	for _, heatsFirst := range []bool{true, false} {
		who, where, raw := madeDay(t, heatsFirst)
		cut := len(raw) * 3 / 5
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			part := raw[:cut]
			switch r.URL.Path {
			case "/release":
				host := "http://" + r.Host
				json.NewEncoder(w).Encode(map[string]any{"assets": []asset{
					{"day.tar.ab", int64(len(raw) - cut), host + "/ab"}, {"day.tar.aa", int64(cut), host + "/aa"}}})
				return
			case "/ab":
				part = raw[cut:]
			}
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(part))
		}))
		old := release
		release = func(time.Time, string) string { return srv.URL + "/release" }
		dir := t.TempDir()
		a, b := testDay+3500.0, testDay+3700.0 // in two of the half hours
		rough, exact, err := Quick(context.Background(), dir, false, a, b, nil)
		if err != nil || exact == nil {
			t.Fatalf("heats first %v: %v", heatsFirst, err)
		}
		if len(rough) < 700 {
			t.Errorf("only %d aircraft", len(rough))
		}
		for _, tr := range rough {
			for _, p := range tr.Points[1 : len(tr.Points)-1] {
				if d := geo.Distance(where(tr.Hex, p.T-testDay), geo.LatLon{Lat: p.Lat, Lon: p.Lon}); d > 200 {
					t.Fatalf("%06x is %.0f m off", tr.Hex, d)
				}
				if want := 2100*feet - geo.SeaLevel(geo.LatLon{Lat: p.Lat, Lon: p.Lon}); math.Abs(float64(p.Alt)-want) > 3 {
					t.Fatalf("altitude %.0f m, want %.0f", p.Alt, want)
				}
			}
			if tr.Meta.Callsign != "" && tr.Meta.Callsign != fmt.Sprintf("N%x", tr.Hex) {
				t.Fatalf("%06x is called %q", tr.Hex, tr.Meta.Callsign)
			}
		}
		ask := []uint32{who[0], who[len(who)/2], who[len(who)-1]} // of the first and last folders too
		for range 2 {
			got, err := exact(context.Background(), ask, nil)
			if err != nil || len(got) != 3 {
				t.Fatalf("got %d of 3 tracks: %v", len(got), err)
			}
			for _, tr := range got {
				if !slices.Contains(ask, tr.Hex) || tr.Meta.Type != "C172" {
					t.Errorf("got %+v", tr.Meta)
				}
				for _, p := range tr.Points {
					if d := geo.Distance(where(tr.Hex, p.T-testDay), geo.LatLon{Lat: p.Lat, Lon: p.Lon}); d > 1 || p.T < a || p.T > b {
						t.Fatalf("%06x is %.1f m off at %.0f", tr.Hex, d, p.T-testDay)
					}
				}
			}
			ask = addresses(got)
			srv.Close() // the second time, all is on disk
		}
		release = old
	}
}

func addresses(l []Track) (out []uint32) {
	for _, t := range l {
		out = append(out, t.Hex)
	}
	return out
}

// Regional exact lookups can bracket a gap with a report on either side.
// A worldwide lookup must keep its original strict window.
func TestQuickExactGap(t *testing.T) {
	ctx := context.Background()
	q := quick{dir: t.TempDir()}
	day := time.Unix(testDay, 0).UTC()
	tr := Track{Hex: 123, Points: []Point{{T: testDay + 20}, {T: testDay + 150}}}
	if err := writeDay(q.exactFile(day), []Track{tr}); err != nil {
		t.Fatal(err)
	}
	for _, regional := range []bool{true, false} {
		got, err := q.exact(ctx, []uint32{tr.Hex}, testDay+40, testDay+120, regional, nil)
		if err != nil {
			t.Fatal(err)
		}
		if regional {
			if len(got) != 1 || len(got[0].Points) != 2 || got[0].Points[0].T != tr.Points[0].T || got[0].Points[1].T != tr.Points[1].T {
				t.Fatalf("missing gap endpoints: %+v", got)
			}
		} else if len(got) != 0 {
			t.Fatalf("unexpected global track: %+v", got)
		}
	}
}
