package softmodem

import (
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"testing"
)

func TestV23Loopback(t *testing.T) {
	for _, c := range []Channel{High, Low} {
		for _, alaw := range []bool{false, true} {
			t.Run(fmt.Sprintf("%.0f-%s", c.Baud, map[bool]string{false: "PCMU", true: "PCMA"}[alaw]), func(t *testing.T) {
				tx, rx := NewTX(c), NewRX(c)
				pcm := make([]int16, 160)
				for i := 0; i < 20; i++ {
					tx.Samples(pcm)
					rx.Samples(pcm)
				}
				want := make([]byte, 256)
				for i := range want {
					want[i] = byte(i)
				}
				if err := tx.Queue(want); err != nil {
					t.Fatal(err)
				}
				var got []byte
				noise := rand.New(rand.NewSource(1))
				for i := 0; i < int(2560/c.Baud/.02)+100; i++ {
					tx.Samples(pcm)
					for j := range pcm {
						pcm[j] = Decode(Encode(pcm[j], alaw), alaw) + int16(noise.Intn(101)-50)
					}
					got = append(got, rx.Samples(pcm)...)
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("baud %.0f got %d bytes want %d, errors %d; first bytes %x", c.Baud, len(got), len(want), rx.FramingErrors, got[:minLen(len(got), 24)])
				}
				rx.Samples(make([]int16, 800))
				if rx.Carrier {
					t.Fatal("carrier retained after silence")
				}
			})
		}
	}
}
func minLen(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func TestG711Goldens(t *testing.T) {
	if Encode(0, false) != 255 || Decode(255, false) != 0 || Encode(0, true) != 0xd5 || Decode(0xd5, true) != 8 {
		t.Fatal("G.711 silence codes")
	}
	for _, alaw := range []bool{false, true} {
		for i := -32768; i < 32768; i += 64 {
			delta := i - int(Decode(Encode(int16(i), alaw), alaw))
			if delta < -1024 || delta > 1024 {
				t.Fatal("G.711 excessive error", i, delta)
			}
		}
	}
}

// Independent mathematical FSK source: no TX framing/timing helpers are used.
// Exercise arbitrary phase, clock error, chunk boundaries and opposite-channel
// echo. This is synthetic DSP evidence, not an independent hardware modem.
func TestIndependentFSKSource(t *testing.T) {
	for _, channel := range []Channel{High, Low} {
		for _, ppm := range []float64{-200, 200} {
			t.Run(fmt.Sprintf("%.0f/%gppm", channel.Baud, ppm), func(t *testing.T) {
				want := []byte{0, 255, 0x55, 0xaa, 1, 0x80, 0x7e, 0x10, 0x32, 0x16}
				bits := make([]int, 32)
				for i := range bits {
					bits[i] = 1
				}
				for _, b := range want {
					bits = append(bits, 0)
					for i := 0; i < 8; i++ {
						bits = append(bits, int(b>>i)&1)
					}
					bits = append(bits, 1)
				}
				for i := 0; i < 8; i++ {
					bits = append(bits, 1)
				}
				rx := NewRX(channel)
				period := 8000 / channel.Baud / (1 + ppm/1e6)
				phase := 1.731
				var got []byte
				chunk := make([]int16, 0, 137)
				echo := Low
				if channel.Baud == 75 {
					echo = High
				}
				for n := 0; n < int(float64(len(bits))*period); n++ {
					bit := bits[int(float64(n)/period)]
					hz := channel.Space
					if bit == 1 {
						hz = channel.Mark
					}
					phase += 2 * math.Pi * hz / 8000
					x := 6000*math.Sin(phase) + 1200*math.Sin(2*math.Pi*echo.Mark*float64(n)/8000)
					chunk = append(chunk, Decode(Encode(int16(x), false), false))
					if len(chunk) == cap(chunk) {
						got = append(got, rx.Samples(chunk)...)
						chunk = chunk[:0]
					}
				}
				got = append(got, rx.Samples(chunk)...)
				if !bytes.Equal(got, want) {
					t.Fatalf("independent source decoded %x, want %x", got, want)
				}
			})
		}
	}
}

func TestOppositeChannelIsNotCarrier(t *testing.T) {
	for _, channel := range []Channel{High, Low} {
		opposite := Low
		if channel.Baud == 75 {
			opposite = High
		}
		rx := NewRX(channel)
		samples := make([]int16, 8000)
		for i := range samples {
			samples[i] = int16(3000 * math.Sin(2*math.Pi*opposite.Mark*float64(i)/8000))
		}
		rx.Samples(samples)
		if rx.Carrier {
			t.Fatalf("opposite channel alone declared carrier at %.0f baud", channel.Baud)
		}
	}
}
