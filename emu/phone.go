package emu

import (
	"errors"
	"fmt"
)

// Bridge is the far end of the phone's serial port for tests that carry the
// bytes themselves (over a socket, or through a modem model). It reproduces the
// timing of the Python UARTBridge: bytes arrive at 1200 baud, 10 bits each, and
// the RXD-low carrier qualification the ROM waits for is scripted.
type Bridge struct {
	board  *Board
	eClock int
	Ticks  int

	Armed    bool
	breakEnd int // -1 when not started

	// TokenOnArm delivers the 06 30 carrier token to the phone when its
	// firmware enables the serial receiver. Use it when no audio path (and so no
	// modem) is there to send the token; the Python lab's synthetic peer does the same.
	TokenOnArm bool

	queue    []queued
	nextPeer int

	PhoneBytes []byte // everything the phone has sent
	Pending    []byte // sent but not yet collected with TakeTX
	PeerBytes  []byte // everything delivered to the phone
}

type queued struct {
	at    int
	value byte
}

func NewBridge(b *Board) *Bridge {
	return &Bridge{board: b, eClock: int(b.EClockHz()), breakEnd: -1}
}

func (g *Bridge) PhoneWrite(value byte) {
	g.PhoneBytes = append(g.PhoneBytes, value)
	g.Pending = append(g.Pending, value)
}

// TakeTX returns and clears the bytes the phone has transmitted since the last call.
func (g *Bridge) TakeTX() []byte {
	out := g.Pending
	g.Pending = nil
	return out
}

// Deliver queues bytes for the phone, spaced like a 1200 baud serial line.
func (g *Bridge) Deliver(data []byte, delayMs int) {
	at := g.Ticks + delayMs*g.eClock/1000
	if at > g.nextPeer {
		g.nextPeer = at
	}
	character := (10*g.eClock + 1199) / 1200
	for _, v := range data {
		g.nextPeer += character
		g.queue = append(g.queue, queued{g.nextPeer, v})
	}
}

func (g *Bridge) AdvanceTicks(n int) {
	g.Ticks += n
	b := g.board
	if g.breakEnd < 0 && b.RAM[0x2B] == 0x32 && b.Chain.Outputs[1]&0x80 != 0 {
		g.breakEnd = g.Ticks + g.eClock*11/10
		b.Inputs[8] = b.input(8, 0) &^ 1
	}
	if g.breakEnd >= 0 && g.Ticks >= g.breakEnd {
		b.Inputs[8] = b.input(8, 0) | 1
	}
	if !g.Armed && b.RAM[0x2D]&0x24 == 0x24 {
		g.Armed = true
		if g.TokenOnArm {
			g.Deliver([]byte{0x06, 0x30}, 5)
		}
	}
	for len(g.queue) > 0 && g.queue[0].at <= g.Ticks {
		v := g.queue[0].value
		g.queue = g.queue[1:]
		b.RX = append(b.RX, v)
		g.PeerBytes = append(g.PeerBytes, v)
	}
}

// nextEvent is the tick of the next scheduled delivery or carrier change, or -1.
func (g *Bridge) nextEvent() int {
	next := -1
	if len(g.queue) > 0 {
		next = g.queue[0].at
	}
	if g.breakEnd >= 0 && g.breakEnd > g.Ticks && (next < 0 || g.breakEnd < next) {
		next = g.breakEnd
	}
	return next
}

// Cleanup is the maintenance-cleanup state the ROM reports when a call ends.
type Cleanup struct{ Reason, Phase int }

// Phone is one emulated Intracom phone wired for a maintenance call-home: the
// synthetic controller, clock and control bus attached, the service-switch
// reset, and a serial bridge. It mirrors the Python CallHomeProbe + ROMPhone.
type Phone struct {
	Board  *Board
	CPU    *CPU
	Bridge *Bridge

	Dialed      []string
	LastCleanup *Cleanup
	Classified  []Classification // every answer the number classifier has given
	Setting     [2]byte          // parameter 004's storage at reset, for comparison

	// ReplyDelayMs is how long after a phone frame the server's answer starts
	// to arrive. A real line adds this turnaround; the Python lab's peer used
	// 250 ms and the ROM does not take an instant reply. Leave it 0 when the
	// bytes already come through an audio path that has its own delay.
	ReplyDelayMs int

	// OnInstruction, if set, is called after each executed instruction.
	OnInstruction func(p *Phone)
}

// EnableAlarmWake attaches the experimental RTC alarm/status wiring and the
// maintenance UART/codec peripherals. A cold reset can retain the previous RTC.
func (p *Phone) EnableAlarmWake(previous *RTC) {
	b := p.Board
	b.RTCAlarmInput8 = true
	b.RTC.EnableDailyAlarm()
	if previous != nil {
		b.RTC.RetainClock(previous)
	}
	if p.Bridge == nil {
		b.Codec = NewTwoWire(0x24)
		p.Bridge = NewBridge(b)
		b.Peer = p.Bridge
	}
}

// NewPhone builds the phone from the decoded ROM and the configuration EEPROM
// image. The image is patched exactly as the Python lab does: no pending
// initialization, a maintenance prefix and destinations, the DES inputs and the
// terminal identifier.
func NewPhone(rom, configuration []byte, terminal [5]byte, plaintext297, key298 [8]byte) (*Phone, error) {
	image := append([]byte(nil), configuration...)
	if len(image) != 0x8000 {
		return nil, errors.New("configuration image must be 32768 bytes")
	}
	image[0x0C75] = 0
	copy(image[0x128C:], []byte{0x9f, 0xff, 0xff})
	copy(image[0x128F:], []byte{0x02, 0x12, 0x34, 0x56, 0x79})
	copy(image[0x12A0:], []byte{0x03, 0x12, 0x34, 0x56, 0x78})
	copy(image[0x12BC:], plaintext297[:])
	copy(image[0x12C4:], key298[:])
	copy(image[0x113C:], terminal[:])
	return NewPhoneFromState(rom, image)
}

// NewPhoneFromState builds the same phone around a configuration image used as
// it is, with nothing patched: a phone that was switched off after an earlier
// call and is switched on again with its settings intact.
func NewPhoneFromState(rom, image []byte) (*Phone, error) {
	if len(image) != 0x8000 {
		return nil, errors.New("configuration image must be 32768 bytes")
	}
	b, err := NewBoard(rom, image)
	if err != nil {
		return nil, err
	}
	b.Inputs[0x4080] = 0x40
	b.Inputs[0] = 0
	b.Chain.ServiceSwitch(true)
	p := &Phone{Board: b}
	copy(p.Setting[:], image[0x1104:0x1106])
	p.CPU = NewCPU(b)

	b.TwoWire = NewEmptyRecordController()
	b.RTC = NewRTC(func() int64 {
		return int64(b.Steps) * int64(b.TicksPerInstruction) * 1_000_000 / int64(b.EClockHz())
	})
	b.Codec = NewTwoWire(0x24)
	p.Bridge = NewBridge(b)
	b.Peer = p.Bridge
	return p, nil
}

// observe is the part of the Python probe's per-instruction instrumentation that
// the call depends on: the firmware assertion trap, the dialer entry and the
// maintenance cleanup report.
func (p *Phone) observe() error {
	c, b := p.CPU, p.Board
	switch {
	case c.PC == 0x6B1F:
		return &Error{"Firmware assertion at $6B1F"}
	case b.Bank() == 1 && c.PC == 0xA591:
		var data []byte
		for offset := 0; offset < 32; offset++ {
			v := b.Read8(c.D() + offset)
			if v == 0 {
				break
			}
			data = append(data, v)
		}
		p.Dialed = append(p.Dialed, string(data))
	case b.Bank() == 3 && c.PC == 0x8E78:
		// The number classifier is returning: the answer is in B, the digits so far at $0518.
		var digits []byte
		for _, v := range b.RAM[0x0518:0x0539] {
			if v == 0 {
				break
			}
			digits = append(digits, v)
		}
		p.Classified = append(p.Classified, Classification{Digits: string(digits), Code: c.B})
	case b.Bank() == 2 && c.PC == 0xB67B:
		p.LastCleanup = &Cleanup{Reason: c.B, Phase: int(b.RAM[0x076C])}
	}
	return nil
}

// advanceWait skips empty time while the CPU is in WAI, up to the next timer
// compare/overflow or the next delivery to the phone. It executes no
// instructions and injects no interrupts. Port of boot_experiment.advance_wait.
func (p *Phone) advanceWait(maximum int) int {
	c, b := p.CPU, p.Board
	if !c.Waiting || c.CCR&flagI != 0 || b.PendingInterrupt() != 0 {
		return 0
	}
	divisor := [4]int{1, 4, 8, 16}[b.RAM[0x24]&3]
	distance := 65536 - b.Timer
	for k := 0; k < 5; k++ {
		d := (b.Read16(0x16+2*k) - b.Timer) & 0xFFFF
		if d == 0 {
			d = 65536
		}
		if d < distance {
			distance = d
		}
	}
	period := b.TicksPerInstruction
	steps := (distance*divisor - b.timerRemainder + period - 1) / period
	if steps < 1 {
		steps = 1
	}
	if maximum < steps {
		steps = maximum
	}
	if p.Bridge != nil {
		if next := p.Bridge.nextEvent(); next >= 0 {
			remaining := next - p.Bridge.Ticks
			modemSteps := (remaining + period - 1) / period
			if modemSteps < 1 {
				modemSteps = 1
			}
			if modemSteps < steps {
				steps = modemSteps
			}
		}
	}
	if steps <= 0 {
		return 0
	}
	b.TicksPerInstruction = period * steps
	b.Tick()
	b.TicksPerInstruction = period
	b.Steps += steps - 1
	return steps
}

// Advance runs the phone for the given number of clock steps, or until the
// condition holds. It reports whether the condition was met.
func (p *Phone) Advance(steps int, until func() bool) (met bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				err = e
				return
			}
			panic(r)
		}
	}()
	end := p.Board.Steps + steps
	last := -1
	for p.Board.Steps < end {
		if until != nil && until() {
			return true, nil
		}
		if !p.CPU.Waiting {
			if err := p.observe(); err != nil {
				return false, err
			}
		}
		if p.advanceWait(end-p.Board.Steps) == 0 {
			p.CPU.Step()
			if p.OnInstruction != nil && p.CPU.Instructions != last && p.CPU.Instructions%2000 == 0 {
				last = p.CPU.Instructions
				p.OnInstruction(p)
			}
		}
	}
	return until != nil && until(), nil
}

// Key holds a key for 25,000 steps, then releases it for another 25,000.
func (p *Phone) Key(key byte) error {
	if err := p.Board.Chain.Key(key, true); err != nil {
		return err
	}
	_, err := p.Advance(25000, nil)
	p.Board.Chain.Key(key, false)
	if err != nil {
		return err
	}
	_, err = p.Advance(25000, nil)
	return err
}

func (p *Phone) TypeKeys(keys string) error {
	for i := 0; i < len(keys); i++ {
		if err := p.Key(keys[i]); err != nil {
			return err
		}
	}
	return nil
}

// StartMaintenanceCall boots the phone, enters the service PIN and the
// maintenance command 935, and runs until the firmware enables its serial
// receiver, which is when it is waiting for the server.
func (p *Phone) StartMaintenanceCall() error {
	if _, err := p.Advance(400000, nil); err != nil {
		return err
	}
	if err := p.TypeKeys("555657#935#"); err != nil {
		return err
	}
	armed, err := p.Advance(20000000, func() bool { return p.Bridge.Armed })
	if err != nil {
		return err
	}
	if !armed {
		return fmt.Errorf("the ROM never enabled its serial receiver; display %q", p.Board.LCDLines())
	}
	if len(p.Dialed) == 0 || len(p.Bridge.PhoneBytes) != 0 {
		return errors.New("the ROM reached the call without dialing, or transmitted early")
	}
	return nil
}

// Exchange feeds bytes from the server into the phone, runs it for one 20 ms
// audio slice (or a 2 ms idle slice when there are none), and returns what the
// phone transmitted meanwhile. Same pacing as the Python harness.
func (p *Phone) Exchange(data []byte) ([]byte, error) {
	if len(data) > 0 {
		p.Bridge.Deliver(data, p.ReplyDelayMs)
	}
	ms := 2
	if len(data) > 0 {
		ms = 20
	}
	steps := ms * p.Bridge.eClock / (1000 * p.Board.TicksPerInstruction)
	if _, err := p.Advance(steps, nil); err != nil {
		return nil, err
	}
	return p.Bridge.TakeTX(), nil
}
