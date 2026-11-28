package emu

import (
	"bytes"
	"errors"
	"fmt"
)

// The phone's ROM chip is wired so that two data lines are swapped between the
// chip and the CPU. A raw dump therefore has bits 4 and 5 of every byte exchanged
// relative to what the CPU sees; swapping them back gives the code the 68HC11
// executes. The swap is its own inverse.
func swapBits45(b byte) byte { return b&0xCF | (b&0x10)<<1 | (b&0x20)>>1 }

// DecodeDump turns a raw dump of the firmware chip into the 128 KiB image the
// emulator runs. Accepts a 256 KiB dump whose two halves are identical (the chip
// is mirrored) or a single 128 KiB half.
func DecodeDump(raw []byte) ([]byte, error) {
	switch len(raw) {
	case 0x40000:
		if !bytes.Equal(raw[:0x20000], raw[0x20000:]) {
			return nil, errors.New("the two 128 KiB halves of this dump differ; give one half, or a mirrored dump")
		}
		raw = raw[:0x20000]
	case 0x20000:
	default:
		return nil, fmt.Errorf("a dump is 128 KiB or a mirrored 256 KiB, got %d bytes", len(raw))
	}
	out := make([]byte, len(raw))
	for i, b := range raw {
		out[i] = swapBits45(b)
	}
	return out, nil
}

// EncodeDump is the reverse, for tests.
func EncodeDump(image []byte) []byte {
	out := make([]byte, len(image))
	for i, b := range image {
		out[i] = swapBits45(b)
	}
	return out
}

// FactoryConfiguration boots the firmware from reset with an erased EEPROM, the
// way a phone starts when it has never been set up, and returns the EEPROM as
// the firmware initialised it. It stops at the point the firmware registers its
// keypad handler. The image is software-generated, not a dump of a real phone.
func FactoryConfiguration(rom []byte) (config []byte, instructions int, err error) {
	b, err := NewBoard(rom, nil)
	if err != nil {
		return nil, 0, err
	}
	b.Inputs[8] = 0
	p := &Phone{Board: b, CPU: NewCPU(b)}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*Error)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	const limit = 50_000_000
	for b.Steps < limit {
		if p.CPU.PC == 0x6B1F {
			return nil, p.CPU.Instructions, errors.New("the firmware stopped itself on a failed assertion")
		}
		if b.Read16(0x340) != 0 {
			return append([]byte(nil), b.Config.Data...), p.CPU.Instructions, nil
		}
		if p.advanceWait(limit-b.Steps) == 0 {
			p.CPU.Step()
		}
	}
	return nil, p.CPU.Instructions, errors.New("the firmware never reached its keypad handler")
}
