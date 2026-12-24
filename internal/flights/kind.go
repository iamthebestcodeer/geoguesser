package flights

import (
	_ "embed"
	"strings"
	"sync"
)

// Kind is what makes an aircraft's noise.
type Kind uint8

const (
	Unknown Kind = iota
	Propeller
	Helicopter
	Jet
	Fast // a jet or a quick propeller aircraft, which is not known
)

// fastCategory stands for Fast where transponders tell a category.
const fastCategory = "fast"

func (k Kind) String() string {
	return [...]string{"unknown type", "propeller", "helicopter", "jet", "fast aircraft"}[k]
}

// Tonal reports whether the aircraft may make the steady hum whose Doppler
// shift can be followed. Unknown types count, so none is ruled out by mistake.
func (k Kind) Tonal() bool { return k != Jet }

// types.txt lists ICAO type designators with their description codes, such as
// L1P: landplane, one engine, piston. From github.com/Mictronics/readsb-protobuf.
//
//go:embed types.txt
var typeList string

var types = sync.OnceValue(func() map[string]string {
	m := map[string]string{}
	for line := range strings.Lines(typeList) {
		if c, d, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			m[c] = d
		}
	}
	return m
})

// Kind classifies the aircraft by its type, or else its transponder category.
func (m Meta) Kind() Kind {
	if d := types()[m.Type]; d != "" {
		switch {
		case d[0] == 'H' || d[0] == 'G' || d[0] == 'T':
			return Helicopter
		case d[2] == 'P' || d[2] == 'T':
			return Propeller
		case d[2] == 'J':
			return Jet
		}
	}
	switch m.Category {
	case "A3", "A4", "A5", "A6":
		return Jet
	case "A7":
		return Helicopter
	case fastCategory:
		return Fast
	}
	return Unknown
}
