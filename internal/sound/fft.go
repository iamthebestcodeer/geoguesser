package sound

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// fft transforms x in place; its length must be a power of two. tw is from twiddles.
func fft(x, tw []complex128) {
	n := len(x)
	shift := bits.LeadingZeros(uint(n)) + 1
	for i := range x {
		if j := int(bits.Reverse(uint(i)) >> shift); j > i {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size *= 2 {
		half, step := size/2, n/size
		for s := 0; s < n; s += size {
			for k := range half {
				a, b := x[s+k], x[s+k+half]*tw[k*step]
				x[s+k], x[s+k+half] = a+b, a-b
			}
		}
	}
}

func twiddles(n int) []complex128 {
	tw := make([]complex128, n/2)
	for i := range tw {
		tw[i] = cmplx.Rect(1, -2*math.Pi*float64(i)/float64(n))
	}
	return tw
}
