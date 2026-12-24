//go:build !amd64

package sound

import "slices"

func addRows(acc, a, b, c, d []float32, w [4]float32) {
	addScalar(acc, a, b, c, d, w)
}

func levelIndex(v []float32, x float32) int {
	i, _ := slices.BinarySearch(v, x)
	return i
}
