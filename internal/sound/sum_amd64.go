package sound

import "golang.org/x/sys/cpu"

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
