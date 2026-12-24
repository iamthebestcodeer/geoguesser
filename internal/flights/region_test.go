package flights

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"geoguesser/internal/geo"
)

func TestRegionalHeatCache(t *testing.T) {
	file := filepath.Join(t.TempDir(), "half.heat.region")
	box := geo.Box{South: 10, North: 11, West: 10, East: 11}
	row := func(id uint32, lat, lon int32) []byte {
		b := make([]byte, heatEntry)
		binary.LittleEndian.PutUint32(b, id)
		binary.LittleEndian.PutUint32(b[4:], uint32(lat))
		binary.LittleEndian.PutUint32(b[8:], uint32(lon))
		return b
	}
	mark, name, inside := row(heatMark, 0, 0), row(1, heatInfo, 0), row(1, 10e6, 11e6)
	input := bytes.Join([][]byte{row(180, 0, 0), mark, name}, nil)
	rng := rand.New(rand.NewPCG(7, 9))
	for range 200 {
		input = append(input, row(rng.Uint32()&0xffffff, -1, rng.Int32())...)
	}
	input = append(input, inside...)
	zip := func(b []byte) []byte {
		var out bytes.Buffer
		z := gzip.NewWriter(&out)
		z.Write(b)
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	raw := zip(input)
	check := func(src []byte, area geo.Box, want []byte) {
		t.Helper()
		got, err := heatRecords(src, area, file)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("got %d bytes, want %d: %v", len(got), len(want), err)
		}
	}
	expected := bytes.Join([][]byte{mark, name, inside}, nil)
	check(raw, box, expected)
	check(raw, box, expected)
	saved, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	saved[len(saved)-1] ^= 1
	if err := os.WriteFile(file, saved, 0600); err != nil {
		t.Fatal(err)
	}
	check(raw, box, expected)
	check(raw, geo.World, input)
	box.East = 10.5
	check(raw, box, expected[:2*heatEntry])
	check(zip(append(input, row(2, 10e6, 10e6)...)), box, append(expected[:2*heatEntry:2*heatEntry], row(2, 10e6, 10e6)...))
	if _, err := heatRecords(raw[:len(raw)-5], box, file); err == nil {
		t.Fatal("truncated source reused cache")
	}
}
