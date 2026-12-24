//go:build !amd64

package sound

func addRows(acc, a, b, c, d []float32, w [4]float32) {
	addScalar(acc, a, b, c, d, w)
}
