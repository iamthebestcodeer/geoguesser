package weather

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Only one regional response is kept, with the request and contents
// covered by a single digest. No recording or guessed place is stored.
const forecastFile = "regional-weather.cache"
const maxForecast = 4 << 20

func digest(url string, data []byte) []byte {
	h := sha256.New()
	io.WriteString(h, url)
	h.Write([]byte{0})
	h.Write(data)
	return h.Sum(nil)
}

func readForecast(dir, url string) []byte {
	if dir == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(dir, forecastFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || time.Since(info.ModTime()) > 7*24*time.Hour {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxForecast+sha256.Size+1))
	if err != nil || len(b) <= sha256.Size || len(b) > maxForecast+sha256.Size {
		return nil
	}
	data := b[sha256.Size:]
	if !bytes.Equal(b[:sha256.Size], digest(url, data)) {
		return nil
	}
	return data
}

// Failure to cache must never prevent a successful lookup.
func saveForecast(dir, url string, data []byte) {
	if dir == "" || len(data) > maxForecast {
		return
	}
	f, err := os.CreateTemp(dir, ".weather-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(digest(url, data))
	if err == nil {
		_, err = f.Write(data)
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return
	}
	os.Rename(f.Name(), filepath.Join(dir, forecastFile))
}
