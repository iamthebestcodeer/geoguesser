package sound

import (
	"slices"

	"golang.org/x/sys/cpu"
)

func addRows(acc, a, b, c, d []float32, w [4]float32) {
	n := 0
	if cpu.X86.HasAVX && len(acc) >= 8 {
		n = len(acc) &^ 7
		addAVX(&acc[0], &a[0], &b[0], &c[0], &d[0], &w, n)
	}
	addScalar(acc[n:], a[n:], b[n:], c[n:], d[n:], w)
}

//go:noescape
func addAVX(acc, a, b, c, d *float32, w *[4]float32, n int)

// Scan short sorted windows eight levels at a time. Use the standard
// ordering for NaNs (which sort before all numbers).
func levelIndex(v []float32, x float32) int {
	if cpu.X86.HasAVX && len(v) >= 8 && x == x && v[0] == v[0] {
		return lowerAVX(&v[0], len(v), x)
	}
	i, _ := slices.BinarySearch(v, x)
	return i
}

//go:noescape
func lowerAVX(v *float32, n int, x float32) int
