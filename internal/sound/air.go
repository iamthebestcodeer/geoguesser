package sound

import (
	"math"
	"slices"
	"time"
)

// Layer is the air at one height.
type Layer struct {
	Height       float64 // metres above sea level
	Temperature  float64 // Celsius
	WindE, WindN float64 // metres per second the air moves east and north
}

const (
	airStep = 50.0    // metres between tabulated heights
	airTop  = 12000.0 // metres
	lapse   = 0.0065  // degrees a metre, in the standard atmosphere
)

// Air is the atmosphere sound crosses on its way down.
//
// Its layers bend the sound's way, but along it the horizontal part of its
// slowness stays the same, and halfway it runs parallel to the straight line.
// So a straight line through air with the average speed and wind of the heights
// between gives both the delay and the shift.
type Air struct {
	// Integrals from sea level up to each multiple of airStep.
	speed, windE, windN []float64
}

// NewAir makes the atmosphere of measured layers, held or lapsed beyond them.
func NewAir(layers []Layer) *Air {
	layers = slices.Clone(layers)
	slices.SortFunc(layers, func(a, b Layer) int {
		if a.Height < b.Height {
			return -1
		}
		return 1
	})
	at := func(z float64) (c, e, n float64) {
		i := 0
		for i < len(layers) && layers[i].Height < z {
			i++
		}
		var t float64
		switch {
		case i == 0:
			t, e, n = layers[0].Temperature, layers[0].WindE, layers[0].WindN
		case i == len(layers):
			l := layers[i-1]
			t, e, n = l.Temperature-lapse*(z-l.Height), l.WindE, l.WindN
		default:
			a, b := layers[i-1], layers[i]
			f := (z - a.Height) / (b.Height - a.Height)
			t, e, n = lerp(a.Temperature, b.Temperature, f), lerp(a.WindE, b.WindE, f), lerp(a.WindN, b.WindN, f)
		}
		return 331.3 * math.Sqrt(max(1+t/273.15, 0.5)), e, n
	}
	a := &Air{speed: []float64{0}, windE: []float64{0}, windN: []float64{0}}
	for z := airStep / 2; z < airTop; z += airStep {
		c, e, n := at(z)
		k := len(a.speed) - 1
		a.speed = append(a.speed, a.speed[k]+c*airStep)
		a.windE = append(a.windE, a.windE[k]+e*airStep)
		a.windN = append(a.windN, a.windN[k]+n*airStep)
	}
	return a
}

// UsualAir is still air of New York's usual temperature at that time of year,
// for when the weather is not known.
func UsualAir(t time.Time) *Air {
	return NewAir([]Layer{{Temperature: 12.5 - 12*math.Cos(2*math.Pi*(float64(t.YearDay())-20)/365)}})
}

// Off is the air with its temperature and wind off by that much throughout.
func (a *Air) Off(temperature, windE, windN float64) *Air {
	b := &Air{slices.Clone(a.speed), slices.Clone(a.windE), slices.Clone(a.windN)}
	for i := range b.speed {
		z := float64(i) * airStep
		b.speed[i] += 0.6 * temperature * z // metres per second a degree
		b.windE[i] += windE * z
		b.windN[i] += windN * z
	}
	return b
}

// between is the average speed of sound and wind from one height to another.
func (a *Air) between(z0, z1 float64) (speed float64, wind Vec) {
	z0, z1 = max(z0, 0), max(z1, 0)
	if z1-z0 < airStep {
		z1 = z0 + airStep
	}
	z1 = min(z1, airTop-airStep)
	z0 = min(z0, z1-airStep)
	at := func(t []float64, z float64) float64 {
		i := int(z / airStep)
		return lerp(t[i], t[i+1], z/airStep-float64(i))
	}
	d := z1 - z0
	return (at(a.speed, z1) - at(a.speed, z0)) / d,
		Vec{(at(a.windE, z1) - at(a.windE, z0)) / d, (at(a.windN, z1) - at(a.windN, z0)) / d, 0}
}
