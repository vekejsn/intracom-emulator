// Package softmodem implements experimental sample-driven V.23 FSK at 8 kHz.
// This is not Bell 212A: no DPSK or scrambler is used. Analog interoperability
// and the Intracom phone's actual carrier acquisition remain unverified.
package softmodem

import (
	"errors"
	"math"
)

const SampleRate = 8000

type Channel struct{ Baud, Mark, Space float64 }

var High = Channel{1200, 1300, 2100}
var Low = Channel{75, 390, 450}

func Channels(role string) (tx, rx Channel, err error) {
	switch role {
	case "rx1200_tx75":
		return Low, High, nil
	case "rx75_tx1200":
		return High, Low, nil
	default:
		return Channel{}, Channel{}, errors.New("choose an explicit V.23 server channel role")
	}
}

// TX continuously emits mark while idle and phase-continuous 8N1, LSB-first,
// when queued. Fractional sample/bit timing is retained between media packets.
type TX struct {
	c                Channel
	phase, remaining float64
	bits             uint16
	left             int
	queue            []byte
}

func NewTX(c Channel) *TX { return &TX{c: c} }
func (t *TX) Queue(data []byte) error {
	if len(t.queue)+len(data) > 8192 {
		return errors.New("softmodem transmit queue overflow")
	}
	t.queue = append(t.queue, data...)
	return nil
}
func (t *TX) Busy() bool { return len(t.queue) > 0 || t.left > 0 }
func (t *TX) Samples(out []int16) {
	for i := range out {
		if t.remaining <= 0 {
			if t.left == 0 {
				t.bits = 1
				t.left = 1
				if len(t.queue) > 0 {
					t.bits = uint16(t.queue[0])<<1 | 1<<9
					t.left = 10
					t.queue = t.queue[1:]
				}
			} else {
				t.bits >>= 1
			}
			t.left--
			t.remaining += SampleRate / t.c.Baud
		}
		freq := t.c.Space
		if t.bits&1 != 0 {
			freq = t.c.Mark
		}
		out[i] = int16(math.Round(6000 * math.Sin(t.phase)))
		t.phase = math.Mod(t.phase+2*math.Pi*freq/SampleRate, 2*math.Pi)
		t.remaining--
	}
}

// A least-squares two-tone discriminator compares residual energies, rather
// than raw short-window Goertzel magnitudes (biased by phase at 1200 baud).
type tone struct {
	sin, cos        []float64
	ss, cc, sc, det float64
}

func newTone(n int, hz float64) tone {
	t := tone{sin: make([]float64, n), cos: make([]float64, n)}
	for i := range t.sin {
		p := 2 * math.Pi * hz * float64(i) / SampleRate
		t.sin[i] = math.Sin(p)
		t.cos[i] = math.Cos(p)
		t.ss += t.sin[i] * t.sin[i]
		t.cc += t.cos[i] * t.cos[i]
		t.sc += t.sin[i] * t.cos[i]
	}
	t.det = t.ss*t.cc - t.sc*t.sc
	return t
}
func (t tone) energy(samples []float64, start int) float64 {
	var s, c float64
	for i := range samples {
		x := samples[(start+i)%len(samples)]
		s += x * t.sin[i]
		c += x * t.cos[i]
	}
	return (t.cc*s*s + t.ss*c*c - 2*t.sc*s*c) / t.det
}

type RX struct {
	c                       Channel
	mark, space             tone
	window                  []float64
	index, filled           int
	clock, next             float64
	previous, idle          int
	bit                     int
	value                   byte
	carrierSamples, silence int
	Carrier                 bool
	FramingErrors           int
	filter                  [2]float64
	previousInput           [2]float64
	inputPower, bandPower   float64
}

func NewRX(c Channel) *RX {
	n := int(math.Round(SampleRate / c.Baud))
	return &RX{c: c, mark: newTone(n, c.Mark), space: newTone(n, c.Space), window: make([]float64, n), previous: 1, bit: -1}
}
func (r *RX) Samples(samples []int16) []byte {
	var out []byte
	period := SampleRate / r.c.Baud
	for _, sample := range samples {
		r.clock++
		x := float64(sample)
		r.inputPower += (x*x - r.inputPower) / 128
		// Two-pole channel separation rejects local opposite-channel echo.
		// Carrier qualification also compares in-band and total input power.
		a := math.Exp(-2 * math.Pi * 650 / SampleRate)
		for stage := 0; stage < 2; stage++ {
			if r.c.Baud == 1200 {
				y := a*r.filter[stage] + (1+a)/2*(x-r.previousInput[stage])
				r.previousInput[stage] = x
				r.filter[stage] = y
			} else {
				r.filter[stage] += (1 - a) * (x - r.filter[stage])
			}
			x = r.filter[stage]
		}
		r.bandPower += (x*x - r.bandPower) / 128
		r.window[r.index] = x
		r.index = (r.index + 1) % len(r.window)
		if r.filled < len(r.window) {
			r.filled++
			continue
		}
		var power float64
		for _, v := range r.window {
			power += v * v
		}
		power /= float64(len(r.window))
		if power > 10000 && r.bandPower > r.inputPower*0.25 {
			r.carrierSamples++
			r.silence = 0
			if r.carrierSamples >= 160 {
				r.Carrier = true
			}
		} else {
			r.silence++
			r.carrierSamples = 0
			if r.silence >= 400 {
				r.Carrier = false
				r.bit = -1
				r.idle = 0
			}
		}
		decision := 0
		if r.mark.energy(r.window, r.index) >= r.space.energy(r.window, r.index) {
			decision = 1
		}
		if !r.Carrier {
			r.previous = decision
			continue
		}
		if r.bit < 0 {
			if decision == 1 {
				r.idle++
			}
			if decision == 0 && r.previous == 1 && r.idle >= int(period/2) {
				r.bit = 0
				r.value = 0
				// The detected edge is quantized to the following PCM sample.
				// Centre that half-sample uncertainty rather than accumulating
				// a systematic late bias at 6.67 samples/bit.
				r.next = r.clock + 1.5*period - 0.5
				r.idle = 0
			}
		} else if r.clock >= r.next {
			if r.bit < 8 {
				r.value |= byte(decision) << r.bit
				r.bit++
				r.next += period
			} else {
				if decision == 1 {
					out = append(out, r.value)
					r.idle = int(period / 2)
				} else {
					r.FramingErrors++
					r.idle = 0
				}
				r.bit = -1
			}
		}
		r.previous = decision
	}
	return out
}
