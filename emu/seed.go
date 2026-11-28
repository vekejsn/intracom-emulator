package emu

import (
	"errors"
	"fmt"
)

// SeedCallRecord returns a copy of a configuration image with one synthetic call
// record stored the way the phone stores a real one: it runs the ROM's own
// record-append routine ($DEF1) on a scratch board, so the headers and slot
// layout are the ROM's and only the record's contents are made up. The digits
// are 123456789012, the phone clock reads 11-12 13:45, and the numeric fields
// are arbitrary identifiers, not billing units. Port of
// accounting_fixture.seed_record.
func SeedCallRecord(rom, configuration []byte) ([]byte, error) {
	if len(configuration) != 0x8000 {
		return nil, errors.New("expected a 32 KiB configuration")
	}
	for _, v := range configuration[0x0C7A:0x0C98] {
		if v != 0 {
			return nil, errors.New("seeding needs empty record headers")
		}
	}
	for _, v := range configuration[0x4000 : 0x4000+28] {
		if v != 0xFF {
			return nil, errors.New("seeding needs an erased first record slot")
		}
	}

	inner := make([]byte, 22)
	copy(inner, []byte{0x12, 0x34, 0x56, 0x78, 0x90, 0x12, 0xFF, 0xFF})
	t := 11 + (12 << 4) + (13 << 9) // month, day, hour packed into 16 bits
	inner[8], inner[9] = byte(t>>8), byte(t)
	inner[10] = 45 // minute
	put16 := func(at, v int) { inner[at], inner[at+1] = byte(v>>8), byte(v) }
	put16(11, 6789)
	put32 := func(at, v int) {
		inner[at], inner[at+1], inner[at+2], inner[at+3] = byte(v>>24), byte(v>>16), byte(v>>8), byte(v)
	}
	put32(13, 123456)
	put32(17, 234567)
	inner[21] = 2

	b, err := NewBoard(rom, configuration)
	if err != nil {
		return nil, err
	}
	b.Write8(0x4080, 2)
	b.Write16(0x0061, 0x1000)
	b.Write16(0x063C, 0x1100)
	b.Write16(0x0425, 0x1140)
	c := NewCPU(b)
	c.SP = 0x1E00
	c.CCR = flagI
	copy(b.RAM[0x1300:], inner)
	c.PC = 0xDEF1
	c.push16(0x0180)
	frame := c.SP - 25
	b.Write16(frame+0x1D, 0x1300)
	copy(b.RAM[frame+0x23:], []byte{0x00, 0x05, 0x46, 0x4E}) // context value 345678
	b.Write16(frame+0x27, 1234)

	var runErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				if e, ok := r.(*Error); ok {
					runErr = e
					return
				}
				panic(r)
			}
		}()
		for i := 0; i < 20000 && c.PC != 0x0180; i++ {
			if c.PC == 0x6B1F {
				fail("the ROM's record append reached its assertion")
			}
			c.Step()
		}
	}()
	if runErr != nil {
		return nil, runErr
	}
	if c.PC != 0x0180 || c.D() != 0 || c.SP != 0x1E00 {
		return nil, fmt.Errorf("the ROM's record append did not return cleanly (pc %04X, d %04X, sp %04X)", c.PC, c.D(), c.SP)
	}
	return append([]byte(nil), b.Config.Data...), nil
}
