// Package emu is a 68HC11 ROM execution model of the Intracom payphone: CPU,
// board, keypad, EEPROM, flash, clock and serial port. It is a Go port of the
// Python emulator it was ported from, kept instruction-for-instruction
// compatible so the two could be compared by trace (see testdata/README.md).
//
// Like the original it is functional, not cycle accurate, and every board
// detail is a provisional model of the real hardware.
package emu

import (
	"fmt"
	"strings"
)

// Error is an emulation failure: an illegal instruction, an unmapped address.
type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

func fail(format string, a ...any) { panic(&Error{fmt.Sprintf(format, a...)}) }

// Peer is the far end of the serial port.
type Peer interface {
	PhoneWrite(value byte) // the phone wrote a byte to its serial transmitter
	AdvanceTicks(n int)    // the E-clock advanced
}

type Board struct {
	ROM      []byte // decoded 128 KiB image
	RAM      [0x4000]byte
	External [0x100]byte

	TwoWire        *TwoWire // controller on port A (data PA3, clock PA4)
	RTC            *RTC     // clock on port D (data PD3, clock PD4)
	Codec          *TwoWire // inverted-clock slave on PD0/PD1
	Flash          *Flash
	Config         *ConfigMemory
	Chain          *InputChain
	Peer           Peer
	RTCAlarmInput8 bool // opt-in alarm-status fixture, active low on scanner input 8

	// Inputs are the fixed pin levels the board presents (address -> value).
	Inputs map[int]int

	TicksPerInstruction int
	OscillatorHz        int
	EClockDivider       int

	Timer          int
	timerRemainder int
	Steps          int
	RX             []byte
	TX             []byte
	lastTXStep     int
	sciStatusRead  bool
	spiStatusRead  bool
	spiReceived    byte
	spiResponse    byte

	ddram        [128]byte
	cgram        [64]byte
	lcdAddress   int
	lcdCGRAM     bool
	lcdIncrement bool
	LCDEnabled   bool

	// Counts of notable events by kind ("uart_tx", "bank", ...).
	EventCounts map[string]int
}

// NewBoard builds a phone board with the keypad matrix and configuration
// memory attached (the Python phone_devices=True board).
func NewBoard(rom, configuration []byte) (*Board, error) {
	if len(rom) != 0x20000 {
		return nil, fmt.Errorf("expected decoded unique 128 KiB ROM, got %d bytes", len(rom))
	}
	cfg, err := NewConfigMemory(configuration)
	if err != nil {
		return nil, err
	}
	b := &Board{
		ROM: rom, Config: cfg, Chain: NewInputChain(), Inputs: map[int]int{},
		TicksPerInstruction: 4, OscillatorHz: 4000000, EClockDivider: 4,
		lastTXStep: -100, spiReceived: 0xFF, spiResponse: 0xFF, lcdIncrement: true,
		EventCounts: map[string]int{},
	}
	for i := range b.ddram {
		b.ddram[i] = ' '
	}
	return b, nil
}

func (b *Board) event(kind string) { b.EventCounts[kind]++ }

func (b *Board) Bank() int { return int(b.External[0x80] & 3) }

func (b *Board) EClockHz() float64 { return float64(b.OscillatorHz) / float64(b.EClockDivider) }

func (b *Board) romOffset(address int) (int, bool) {
	if address >= 0x8000 {
		return (3-b.Bank())*0x8000 + address - 0x8000, true
	}
	if address >= 0x4100 && address < 0x8000 {
		return address, true
	}
	return 0, false
}

func (b *Board) configAddress(address int) int {
	return int((b.External[0x80]>>2)&3)*0x2000 + address - 0x2000
}

func (b *Board) input(address, def int) int {
	if v, ok := b.Inputs[address]; ok {
		return v
	}
	return def
}

func (b *Board) Read8(address int) byte {
	address &= 0xFFFF
	if b.Config != nil && address >= 0x2000 && address < 0x4000 {
		return b.Config.Read(b.configAddress(address))
	}
	if offset, ok := b.romOffset(address); ok {
		if b.Flash != nil {
			if b.RAM[0]&0x20 != 0 {
				offset += 0x20000
			}
			return b.Flash.Read(offset)
		}
		return b.ROM[offset]
	}
	if address >= 0x4000 && address <= 0x40FF {
		if _, ok := b.Inputs[address]; address == 0x4080 && ok {
			// The input scanner samples only E0; the low bits are the ROM/EEPROM
			// bank latch and must survive read-modify-write.
			pins := byte(b.Inputs[address]) & 0xE0
			if b.TwoWire != nil && b.TwoWire.SignalPending {
				pins &^= 0x40
				if len(b.TwoWire.Responses) == 0 {
					pins |= 0x40
				}
			}
			return pins | (b.External[0x80] & 0x1F)
		}
		if address == 0x40C0 && b.Chain != nil {
			b.Chain.Latch()
		}
		switch address {
		case 0x4000:
			return 0 // the display is always ready
		case 0x4001:
			mem := b.ddram[:]
			if b.lcdCGRAM {
				mem = b.cgram[:]
			}
			v := mem[b.lcdAddress%len(mem)]
			b.lcdStep(len(mem))
			return v
		}
		return byte(b.input(address, int(b.External[address-0x4000])))
	}
	if address < 0x4000 {
		switch address {
		case 0x0E:
			return byte(b.Timer >> 8)
		case 0x0F:
			return byte(b.Timer)
		case 0x2E:
			var status byte
			if b.Steps-b.lastTXStep >= 2 {
				status = 0xC0
			}
			if len(b.RX) > 0 {
				status |= 0x20
			}
			b.sciStatusRead = true
			return status
		case 0x2F:
			if b.sciStatusRead {
				b.sciStatusRead = false
				if len(b.RX) > 0 {
					v := b.RX[0]
					b.RX = b.RX[1:]
					return v
				}
				return 0
			}
			if len(b.RX) > 0 {
				return b.RX[0]
			}
			return 0
		case 0x29:
			b.spiStatusRead = true
			return b.RAM[0x29]
		case 0x2A:
			if b.spiStatusRead {
				b.RAM[0x29] &= 0x7F
				b.spiStatusRead = false
			}
			if b.Chain != nil {
				return b.spiReceived
			}
			return b.spiResponse
		case 0x00:
			if b.TwoWire != nil {
				port := b.RAM[0]&0xF8 | byte(b.input(0, int(b.RAM[0])))&7
				return b.TwoWire.ReadPort(port, b.RAM[0x26])
			}
			return byte(b.input(address, int(b.RAM[address])))
		case 0x08:
			direction := b.RAM[0x09]
			port := b.RAM[8]&direction | byte(b.input(address, 0))&^direction
			if b.Codec != nil && b.Codec.Active && b.Codec.Selected && direction&1 == 0 {
				port &^= 1
				if b.Codec.Data {
					port |= 1
				}
			}
			if b.RTC != nil {
				return b.RTC.ReadPort(port, direction)
			}
			return port
		case 0x20:
			return byte(b.input(address, int(b.RAM[address])))
		}
		return b.RAM[address]
	}
	fail("Unmapped read $%04X", address)
	return 0
}

func (b *Board) Read16(address int) int {
	return int(b.Read8(address))<<8 | int(b.Read8(address+1))
}

func (b *Board) lcdStep(size int) {
	if b.lcdIncrement {
		b.lcdAddress = (b.lcdAddress + 1) % size
	} else {
		b.lcdAddress = ((b.lcdAddress-1)%size + size) % size
	}
}

func (b *Board) Write8(address int, value byte) {
	address &= 0xFFFF
	if b.Config != nil && address >= 0x2000 && address < 0x4000 {
		if b.Config.Write(b.configAddress(address), value) {
			b.event("configuration_program")
		} else {
			b.event("configuration_command")
		}
		return
	}
	if offset, ok := b.romOffset(address); ok {
		if b.Flash != nil {
			if b.RAM[0]&0x20 != 0 {
				offset += 0x20000
			}
			if b.Flash.Write(offset, value) {
				b.event("image_flash_program")
			} else {
				b.event("image_flash_command")
			}
			return
		}
		b.event("rom_write_ignored")
		return
	}
	if address >= 0x4000 && address <= 0x40FF {
		switch address {
		case 0x4000:
			b.lcdCommand(value)
		case 0x4001:
			mem := b.ddram[:]
			if b.lcdCGRAM {
				mem = b.cgram[:]
			}
			mem[b.lcdAddress%len(mem)] = value
			b.lcdStep(len(mem))
			b.event("lcd_data")
		case 0x4080:
			old := b.Bank()
			b.External[0x80] = value
			if old != b.Bank() {
				b.event("bank")
			}
		case 0x4040:
			b.event("watchdog_access")
			if b.Chain != nil {
				b.Chain.Begin()
			}
		default:
			b.event("unmodeled_external_write")
		}
		b.External[address-0x4000] = value
		return
	}
	if address < 0x4000 {
		switch address {
		case 0x23, 0x25:
			b.RAM[address] &^= value // TFLG: write one to clear
		case 0x2A:
			b.RAM[address] = value
			b.RAM[0x29] |= 0x80
			if b.Chain != nil {
				if b.RTCAlarmInput8 && b.RTC != nil {
					asserted, _ := b.RTC.AlarmOutput()
					if asserted {
						b.Chain.Inputs[1] &^= 1
					} else {
						b.Chain.Inputs[1] |= 1
					}
				}
				b.spiReceived = b.Chain.Transfer(value)
			} else {
				b.spiReceived = b.spiResponse
			}
			b.event("spi_transfer")
		case 0x2F:
			b.TX = append(b.TX, value)
			b.lastTXStep = b.Steps
			b.event("uart_tx")
			if b.Peer != nil {
				b.Peer.PhoneWrite(value)
			}
		case 0x0E, 0x0F:
			b.event("timer_write_ignored")
		default:
			b.RAM[address] = value
			if (address == 0x00 || address == 0x26) && b.TwoWire != nil {
				b.TwoWire.Update(b.RAM[0], b.RAM[0x26])
			}
			if (address == 0x08 || address == 0x09) && b.RTC != nil {
				b.RTC.Update(b.RAM[8], b.RAM[9])
			}
			if (address == 0x08 || address == 0x09) && b.Codec != nil {
				var port, control byte
				if b.RAM[8]&1 != 0 {
					port |= 8
				}
				if b.RAM[8]&2 == 0 {
					port |= 0x10
				}
				if b.RAM[9]&1 != 0 {
					control = 8
				}
				b.Codec.Update(port, control)
			}
		}
		return
	}
	fail("Unmapped write $%04X", address)
}

func (b *Board) Write16(address int, value int) {
	b.Write8(address, byte(value>>8))
	b.Write8(address+1, byte(value))
}

func (b *Board) lcdCommand(value byte) {
	b.event("lcd_command")
	switch {
	case value&0x80 != 0:
		b.lcdCGRAM = false
		b.lcdAddress = int(value & 0x7F)
	case value&0x40 != 0:
		b.lcdCGRAM = true
		b.lcdAddress = int(value & 0x3F)
	case value == 1:
		for i := range b.ddram {
			b.ddram[i] = ' '
		}
		b.lcdCGRAM = false
		b.lcdAddress = 0
	case value == 2:
		b.lcdCGRAM = false
		b.lcdAddress = 0
	case value&0xFC == 4:
		b.lcdIncrement = value&2 != 0
	case value&0xF8 == 8:
		b.LCDEnabled = value&4 != 0
	}
}

// LCDLines returns the two display lines as the Python emulator renders them.
func (b *Board) LCDLines() [2]string {
	var out [2]string
	for i, start := range [2]int{0, 0x40} {
		var s strings.Builder
		for _, v := range b.ddram[start : start+20] {
			if v >= 32 && v < 127 {
				s.WriteByte(v)
			} else {
				fmt.Fprintf(&s, "\\x%02x", v)
			}
		}
		out[i] = s.String()
	}
	return out
}

// Tick advances the E-clock by one scheduler step: timer, output compares, peer.
func (b *Board) Tick() {
	b.Steps++
	previous := b.Timer
	divisor := [4]int{1, 4, 8, 16}[b.RAM[0x24]&3]
	total := b.timerRemainder + b.TicksPerInstruction
	elapsed, remainder := total/divisor, total%divisor
	b.timerRemainder = remainder
	b.Timer = (previous + elapsed) & 0xFFFF
	for channel := 0; channel < 5; channel++ {
		address := 0x16 + 2*channel
		compare := int(b.RAM[address])<<8 | int(b.RAM[address+1])
		distance := (compare - previous) & 0xFFFF
		if distance > 0 && distance <= elapsed {
			b.RAM[0x23] |= 0x80 >> channel
		}
	}
	if previous > b.Timer {
		b.RAM[0x25] |= 0x80
	}
	if b.Peer != nil {
		b.Peer.AdvanceTicks(b.TicksPerInstruction)
	}
}

// PendingInterrupt returns the vector of the highest-priority pending
// interrupt, or 0 if there is none.
func (b *Board) PendingInterrupt() int {
	flags := b.RAM[0x23] & b.RAM[0x22]
	for channel := 0; channel < 5; channel++ {
		if flags&(0x80>>channel) != 0 {
			return 0xFFE8 - 2*channel
		}
	}
	if b.RAM[0x25]&b.RAM[0x24]&0x80 != 0 {
		return 0xFFDE
	}
	control := b.RAM[0x2D]
	ready := b.Steps-b.lastTXStep >= 2
	if (control&0x20 != 0 && control&4 != 0 && len(b.RX) > 0) ||
		(control&0x80 != 0 && control&8 != 0 && ready) ||
		(control&0x40 != 0 && control&8 != 0 && ready) {
		return 0xFFD6
	}
	return 0
}
