package emu

import (
	"errors"
	"strings"
	"time"
)

// ConfigMemory is the phone's 32 KiB configuration EEPROM: four 8 KiB windows,
// immediate page writes after the software-data-protection unlock sequence.
// Port of board_devices.ConfigurationMemory.
type ConfigMemory struct {
	Data    []byte
	command int
	page    int // -1 when no page load is in progress
}

func NewConfigMemory(image []byte) (*ConfigMemory, error) {
	if image != nil && len(image) != 0x8000 {
		return nil, errors.New("configuration image must contain exactly 32768 bytes")
	}
	m := &ConfigMemory{Data: make([]byte, 0x8000), page: -1}
	if image == nil {
		for i := range m.Data {
			m.Data[i] = 0xff
		}
	} else {
		copy(m.Data, image)
	}
	return m, nil
}

func (m *ConfigMemory) Read(address int) byte {
	// The ROM loads a page, then polls it; the first read ends the page load.
	m.page = -1
	return m.Data[address]
}

// Write reports whether the byte was programmed (as opposed to being part of a command).
func (m *ConfigMemory) Write(address int, value byte) bool {
	if m.command == 3 {
		m.command = 0
		m.page = address &^ 63
		m.Data[address] = value
		return true
	}
	if m.page >= 0 {
		if address&^63 == m.page {
			m.Data[address] = value
			return true
		}
		m.page = -1
	}
	expected := [3]struct {
		a int
		v byte
	}{{0x5555, 0xAA}, {0x2AAA, 0x55}, {0x5555, 0xA0}}
	if address == expected[m.command].a && value == expected[m.command].v {
		m.command++
	} else if address == expected[0].a && value == expected[0].v {
		m.command = 1
	} else {
		m.command = 0
	}
	return false
}

// InputChain is the three-byte SPI scan: keypad rows, the service switch and
// the output latch. Port of board_devices.InputChain.
type InputChain struct {
	held    map[byte]bool
	Outputs [3]byte
	pending []byte
	Inputs  [2]byte
	phase   int
}

const keypadKeys = "123A456B789C*0#D"

func NewInputChain() *InputChain {
	return &InputChain{held: map[byte]bool{}, Inputs: [2]byte{0xF0, 0xFF}}
}

func (c *InputChain) Key(key byte, pressed bool) error {
	if strings.IndexByte(keypadKeys, key) < 0 {
		return errors.New("unknown keypad key")
	}
	if pressed {
		c.held[key] = true
	} else {
		delete(c.held, key)
	}
	return nil
}

func (c *InputChain) Begin() { c.phase = 0; c.pending = c.pending[:0] }

// ServiceSwitch holds the candidate service/PIN contact low (scanner input 10).
func (c *InputChain) ServiceSwitch(enabled bool) {
	if enabled {
		c.Inputs[1] &^= 4
	} else {
		c.Inputs[1] |= 4
	}
}

// Handset sets the candidate hook contact (scanner input 3, active low).
func (c *InputChain) Handset(offHook bool) {
	if offHook {
		c.Inputs[1] &^= 8
	} else {
		c.Inputs[1] |= 8
	}
}

func (c *InputChain) OffHook() bool { return c.Inputs[1]&8 == 0 }

func (c *InputChain) Transfer(value byte) byte {
	var rows byte
	for key := range c.held {
		index := strings.IndexByte(keypadKeys, key)
		row, column := index/4, index%4
		if c.Outputs[0]&(1<<column) != 0 {
			rows |= 1 << row
		}
	}
	responses := [3]byte{c.Inputs[1], c.Inputs[0]&0xF0 | rows, 0xFF}
	result := byte(0xFF)
	if c.phase < 3 {
		result = responses[c.phase]
	}
	c.pending = append(c.pending, value)
	c.phase++
	return result
}

func (c *InputChain) Latch() {
	if len(c.pending) == 3 {
		copy(c.Outputs[:], c.pending)
	}
}

// Flash is the two-image, 256-byte-page flash the RAM programmer writes.
// Port of flash_device.ImageFlash.
type Flash struct {
	Data            []byte
	phase           int
	page            int
	Programmed      int
	BlockedPrograms int
	writeProtected  int // -1 none
}

func NewFlash(rom []byte, image []byte) (*Flash, error) {
	if len(rom) != 0x20000 {
		return nil, errors.New("expected one decoded 128 KiB image")
	}
	f := &Flash{page: -1, writeProtected: -1}
	if image != nil {
		if len(image) != 0x40000 {
			return nil, errors.New("expected two saved 128 KiB images")
		}
		f.Data = append([]byte(nil), image...)
	} else {
		f.Data = append(append([]byte(nil), rom...), rom...)
	}
	return f, nil
}

func (f *Flash) Read(address int) byte {
	if f.phase == 3 {
		f.phase = 0
		f.page = -1
	}
	return f.Data[address]
}

func (f *Flash) Write(address int, value byte) bool {
	if f.phase == 3 {
		if f.page < 0 {
			f.page = address &^ 255
		}
		if address&^255 != f.page {
			f.phase = 0
			return false
		}
		if address/0x20000 == f.writeProtected {
			f.BlockedPrograms++
			return false
		}
		f.Data[address] = value
		f.Programmed++
		return true
	}
	low := address & 0x7FFF
	switch f.phase {
	case 0:
		if low == 0x5555 && value == 0x9A {
			f.phase = 1
		} else {
			f.phase = 0
		}
	case 1:
		if low == 0x2AAA && value == 0x65 {
			f.phase = 2
		} else {
			f.phase = 0
		}
	case 2:
		if low == 0x5555 && value == 0x90 {
			f.phase = 3
		} else {
			f.phase = 0
		}
	}
	return false
}

// TwoWire is a synthetic bit-banged two-wire slave on two GPIO lines
// (data on bit 3, clock on bit 4). Port of two_wire.TwoWireSlave.
type TwoWire struct {
	Address int
	OnWrite func(packet []byte)
	ReadFn  func() byte

	// SignalPending marks the empty-record controller, whose queued responses
	// show up on a scanner input.
	SignalPending bool
	Responses     []byte

	Transactions int
	clock        bool
	masterData   bool
	Data         bool
	Active       bool
	phase        phase
	bits         int
	value        int
	packet       []byte
	Selected     bool
	reading      bool
}

type phase int

const (
	phReceive phase = iota
	phAckSetup
	phAck
	phAckEnd
	phSend
	phMasterAckSetup
	phMasterAck
	phSendNext
	phFinished
)

func NewTwoWire(address int) *TwoWire {
	return &TwoWire{Address: address, clock: true, masterData: true, Data: true}
}

func (t *TwoWire) Queue(data []byte) { t.Responses = append(t.Responses, data...) }

func (t *TwoWire) Update(port, control byte) {
	clock := port&0x10 != 0
	masterData := true
	if control&8 != 0 {
		masterData = port&8 != 0
	}
	if t.clock && clock && masterData != t.masterData {
		if !masterData {
			t.Active = true
			t.phase = phReceive
			t.bits, t.value = 0, 0
			t.packet = t.packet[:0]
			t.Selected, t.reading = false, false
			t.Data = true
		} else if t.Active {
			t.Transactions++
			if t.Selected && !t.reading && t.OnWrite != nil && len(t.packet) > 0 {
				t.OnWrite(append([]byte(nil), t.packet[1:]...))
			}
			t.Active = false
			t.Data = true
		}
	} else if t.Active && clock != t.clock {
		if clock {
			t.rising(masterData)
		} else {
			t.falling()
		}
	}
	t.clock = clock
	t.masterData = masterData
}

func (t *TwoWire) rising(masterData bool) {
	switch t.phase {
	case phReceive:
		bit := 0
		if masterData {
			bit = 1
		}
		t.value = t.value<<1 | bit
		t.bits++
		if t.bits == 8 {
			t.packet = append(t.packet, byte(t.value))
			if len(t.packet) == 1 {
				t.Selected = t.value>>1 == t.Address
				t.reading = t.value&1 != 0
			}
			t.phase = phAckSetup
		}
	case phAck:
		t.phase = phAckEnd
	case phSend:
		t.bits++
		if t.bits == 8 {
			t.phase = phMasterAckSetup
		}
	case phMasterAck:
		if !masterData {
			t.phase = phSendNext
		} else {
			t.phase = phFinished
		}
	}
}

func (t *TwoWire) nextByte() {
	var v byte = 0xFF
	switch {
	case t.ReadFn != nil:
		v = t.ReadFn()
	case len(t.Responses) > 0:
		v, t.Responses = t.Responses[0], t.Responses[1:]
	}
	t.value = int(v)
	t.packet = append(t.packet, v)
	t.bits = 0
	t.Data = v&0x80 != 0
	t.phase = phSend
}

func (t *TwoWire) falling() {
	switch t.phase {
	case phAckSetup:
		t.Data = !t.Selected
		t.phase = phAck
	case phAckEnd:
		t.Data = true
		if t.Selected && t.reading {
			t.nextByte()
		} else {
			t.bits, t.value = 0, 0
			t.phase = phReceive
		}
	case phSend:
		t.Data = t.value&(0x80>>t.bits) != 0
	case phMasterAckSetup:
		t.Data = true
		t.phase = phMasterAck
	case phSendNext:
		t.nextByte()
	}
}

func (t *TwoWire) ReadPort(port, control byte) byte {
	if control&8 != 0 {
		return port
	}
	port &^= 8
	if t.Data {
		port |= 8
	}
	return port
}

// NewEmptyRecordController is the synthetic card/record controller on the wire:
// it answers initialization and empty-record queries only, never a success.
func NewEmptyRecordController() *TwoWire {
	t := NewTwoWire(0x32)
	t.SignalPending = true
	t.OnWrite = func(packet []byte) {
		if len(packet) < 3 {
			return
		}
		var sum byte
		for _, b := range packet[:len(packet)-1] {
			sum += b
		}
		if sum != packet[len(packet)-1] || int(packet[1]&31)+3 != len(packet) {
			return
		}
		var response []byte
		switch packet[0] {
		case 1:
			response = []byte{0x81, 0x80, 0x01}
		case 0x0A:
			response = append([]byte{0x88, 0x89}, make([]byte, 9)...)
			response = append(response, checksum(response))
		case 0x12:
			response = append([]byte{0x90, 0x90}, make([]byte, 16)...)
			response = append(response, checksum(response))
		}
		if response != nil {
			t.Queue(response)
		}
	}
	return t
}

func checksum(b []byte) byte {
	var s byte
	for _, v := range b {
		s += v
	}
	return s
}

// RTC is the PCF8583-style clock on the second two-wire bus (address 0x50),
// with an optional daily alarm. Port of rtc_device.RegisterClock.
type RTC struct {
	TwoWire
	seconds        func() int64 // virtual microseconds
	initial        time.Time
	epoch          int64
	registers      [256]byte
	pointer        int
	dailyAlarm     bool
	alarmCheckedAt time.Time
	alarmSequence  uint64
}

func NewRTC(micros func() int64) *RTC {
	return NewRTCAt(micros, time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC))
}

// NewRTCAt starts the clock at a given moment of emulated time.
func NewRTCAt(micros func() int64, initial time.Time) *RTC {
	r := &RTC{seconds: micros, initial: initial}
	r.epoch = micros()
	r.TwoWire = *NewTwoWire(0x50)
	r.OnWrite = r.writeRegisters
	r.ReadFn = r.readRegister
	return r
}

func (r *RTC) now() time.Time {
	return r.initial.Add(time.Duration(r.seconds()-r.epoch) * time.Microsecond)
}

func bcd(v int) byte { return byte(v/10*16 + v%10) }

func (r *RTC) refresh() {
	n := r.now()
	if r.dailyAlarm {
		r.registers[1] = bcd(n.Nanosecond() / int(10*time.Millisecond))
		r.pollAlarm(n)
	}
	r.registers[2] = bcd(n.Second())
	r.registers[3] = bcd(n.Minute())
	r.registers[4] = bcd(n.Hour())
	r.registers[5] = byte(n.Year()%4)<<6 | bcd(n.Day())
	r.registers[6] = bcd(int(n.Month()))
}

func dec(v byte) int { return int(v>>4)*10 + int(v&15) }

func (r *RTC) writeRegisters(data []byte) {
	if len(data) == 0 {
		return
	}
	r.refresh()
	r.pointer = int(data[0])
	changedTime := false
	for _, v := range data[1:] {
		if r.pointer >= 2 && r.pointer <= 6 {
			changedTime = true
		}
		r.registers[r.pointer] = v
		r.pointer = (r.pointer + 1) & 255
	}
	if !changedTime {
		return
	}
	year := r.initial.Year()/4*4 + int(r.registers[5]>>6)
	month, day := dec(r.registers[6]&0x1F), dec(r.registers[5]&0x3F)
	hour, minute, second := dec(r.registers[4]&0x3F), dec(r.registers[3]&0x7F), dec(r.registers[2]&0x7F)
	if year < 1 || year > 9999 || month < 1 || month > 12 || day < 1 || hour > 23 || minute > 59 || second > 59 ||
		day > daysIn(year, month) {
		return // an invalid calendar write is not represented as real time
	}
	r.initial = time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	r.epoch = r.seconds()
	r.alarmCheckedAt = r.now()
}

func daysIn(year, month int) int {
	return time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func (r *RTC) readRegister() byte {
	r.refresh()
	v := r.registers[r.pointer]
	r.pointer = (r.pointer + 1) & 255
	return v
}
