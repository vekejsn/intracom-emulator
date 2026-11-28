package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"intracom_emu/emu"
)

const (
	keypad   = "123A456B789C*0#D"
	maxSteps = 200_000
	maxRunMS = 10_000
	runBatch = 50_000
)

type lab struct {
	mu           sync.Mutex // owns the phone, including all its devices
	rom          []byte
	romHash      string
	phone        *emu.Phone
	card         *emu.CardReader
	service      bool
	running      bool
	resumeOnWake bool
	held         string
	fault        string
	rtcWake      bool
	lastAlarm    uint64
	alarmWakes   int
}

func newLab(rom, config []byte, service, withFlash bool) (*lab, error) {
	l := &lab{rom: rom, romHash: fmt.Sprintf("%x", sha256.Sum256(rom))}
	var flash []byte
	if withFlash {
		f, err := emu.NewFlash(rom, nil)
		if err != nil {
			return nil, err
		}
		flash = f.Data
	}
	return l, l.reset(config, flash, service)
}

// reset retains NVM bytes, but starts the CPU and peripheral state over. The
// constructors copy both images and never write to the files they came from.
func (l *lab) reset(config, flashImage []byte, service bool) error {
	var p *emu.Phone
	var err error
	if service {
		p, err = emu.NewPhoneFromState(l.rom, config)
		if err == nil && flashImage != nil {
			p.Board.Flash, err = emu.NewFlash(l.rom, flashImage)
		}
	} else {
		p, err = emu.NewCustomerPhone(l.rom, config, flashImage)
	}
	if err != nil {
		return err
	}
	if l.rtcWake {
		l.configureRTCWake(p)
	}
	l.card = emu.NewCardReader()
	p.Board.TwoWire = l.card.Bus
	l.phone, l.service, l.running, l.held, l.fault = p, service, false, "", ""
	l.resumeOnWake = false
	return nil
}

func (l *lab) reboot(service bool, offHook *bool) error {
	b := l.phone.Board
	var flash []byte
	if b.Flash != nil {
		flash = b.Flash.Data
	}
	if err := l.reset(b.Config.Data, flash, service); err != nil {
		return err
	}
	if offHook != nil {
		l.phone.Board.Chain.Handset(*offHook)
	}
	return nil
}

// Model wake as a cold boot rather than guessing which interrupt or reset
// circuit the real hardware uses. Keep the current profile and working NVM.
func (l *lab) wake(offHook, resume bool) error {
	if err := l.reboot(l.service, &offHook); err != nil {
		return err
	}
	l.running = resume
	return nil
}

func (l *lab) tick() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running {
		l.advance(runBatch)
	} else if l.rtcWake && l.phone.CPU.Stopped && l.resumeOnWake {
		if err := l.advanceSleepingRTC(tickInterval); err != nil {
			l.fault, l.resumeOnWake = err.Error(), false
		}
	}
}

func (l *lab) advance(steps int) {
	_, err := l.phone.Advance(steps, nil)
	l.afterAdvance(err)
}

func tail[T any](items []T, n int) []T {
	if len(items) > n {
		items = append(items[:0], items[len(items)-n:]...)
	}
	return items
}

func (l *lab) afterAdvance(err error) {
	p := l.phone
	p.Board.TX = tail(p.Board.TX, 32)
	p.Dialed = tail(p.Dialed, 8)
	p.Classified = tail(p.Classified, 8)
	if p.Bridge != nil {
		// The dashboard watches board TX; it isn't a serial peer.
		p.Bridge.PhoneBytes = p.Bridge.PhoneBytes[:0]
		p.Bridge.Pending = p.Bridge.Pending[:0]
	}
	if p.CPU.Stopped {
		l.resumeOnWake = l.running
		l.running = false
	}
	if err != nil && !errors.Is(err, emu.ErrStopped) {
		l.running, l.fault = false, err.Error()
	}
}

type command struct {
	Action  string `json:"action"`
	Steps   int    `json:"steps"`
	Keys    string `json:"keys"`
	Pressed *bool  `json:"pressed"`
	Service *bool  `json:"service"`
	MS      int    `json:"ms"`
	OffHook *bool  `json:"offHook"`
	Resume  *bool  `json:"resume"`
	CardID  string `json:"cardId"`
	Credit  *int   `json:"credit"`
	Nominal *int   `json:"nominal"`
}

func (l *lab) apply(c command) error {
	p := l.phone
	switch c.Action {
	case "reset":
		service := l.service
		if c.Service != nil {
			service = *c.Service
		}
		return l.reboot(service, c.OffHook)
	case "wake":
		if !p.CPU.Stopped {
			return errors.New("phone is not asleep")
		}
		resume := l.resumeOnWake
		if c.Resume != nil {
			resume = *c.Resume
		}
		// Start customer boots off-hook so the idle ROM won't immediately sleep.
		return l.wake(!l.service || p.Board.Chain.OffHook(), resume)
	case "handset":
		if c.OffHook == nil {
			return errors.New("handset requires offHook (true or false)")
		}
		if p.CPU.Stopped && *c.OffHook && !p.Board.Chain.OffHook() {
			return l.wake(true, l.resumeOnWake)
		}
		p.Board.Chain.Handset(*c.OffHook)
	case "pause":
		l.running = false
		l.resumeOnWake = false
	case "sleep_ms":
		return l.sleepMS(c.MS)
	case "insert_card":
		if p.CPU.Stopped || l.fault != "" {
			return errors.New("wake or reset the phone before inserting a card")
		}
		id, err := hex.DecodeString(c.CardID)
		if err != nil || len(id) != 8 {
			return errors.New("cardId must be 16 hex digits")
		}
		credit, nominal := 100, 100
		if c.Credit != nil {
			credit = *c.Credit
		}
		if c.Nominal != nil {
			nominal = *c.Nominal
		}
		if credit < 0 || credit > 65535 {
			return errors.New("credit must be 0..65535")
		}
		return l.card.Insert([8]byte(id), uint16(credit), nominal)
	case "remove_card":
		return l.card.Remove()
	case "run", "step", "run_ms", "type", "tap":
		if p.CPU.Stopped {
			return errors.New("phone is asleep (CPU STOP); wake it or lift the handset")
		}
		if l.fault != "" {
			return errors.New("reset the phone after an emulation fault")
		}
		if c.Action == "run" {
			l.running = true
			return nil
		}
		if l.running && c.Action != "tap" {
			return errors.New("pause the phone first")
		}
		if c.Action == "step" {
			if c.Steps < 1 || c.Steps > maxSteps {
				return fmt.Errorf("steps must be between 1 and %d", maxSteps)
			}
			l.advance(c.Steps)
			return nil
		}
		if c.Action == "run_ms" {
			if c.MS < 1 || c.MS > maxRunMS {
				return fmt.Errorf("ms must be between 1 and %d", maxRunMS)
			}
			b := p.Board
			steps := int(int64(c.MS) * int64(b.EClockHz()) / (1000 * int64(b.TicksPerInstruction)))
			l.advance(steps)
			return nil
		}
		if l.held != "" {
			return errors.New("release held contacts before typing")
		}
		if c.Action == "tap" && len(c.Keys) != 1 {
			return errors.New("tap requires one keypad character")
		}
		if len(c.Keys) < 1 || len(c.Keys) > 32 {
			return errors.New("enter 1 to 32 keypad characters")
		}
		for i := range len(c.Keys) {
			if !strings.ContainsRune(keypad, rune(c.Keys[i])) {
				return errors.New("unknown keypad character")
			}
		}
		l.afterAdvance(p.TypeKeys(c.Keys))
	case "key":
		if len(c.Keys) != 1 || c.Pressed == nil {
			return errors.New("key requires one character and a pressed state")
		}
		if err := p.Board.Chain.Key(c.Keys[0], *c.Pressed); err != nil {
			return err
		}
		l.held = strings.ReplaceAll(l.held, c.Keys, "")
		if *c.Pressed {
			l.held += c.Keys
		}
	default:
		return errors.New("unknown command")
	}
	return nil
}

type state struct {
	Running      bool       `json:"running"`
	Service      bool       `json:"service"`
	OffHook      bool       `json:"offHook"`
	Held         string     `json:"held"`
	Fault        string     `json:"fault"`
	LCD          [2]string  `json:"lcd"`
	LCDEnabled   bool       `json:"lcdEnabled"`
	CPU          emu.State  `json:"cpu"`
	Waiting      bool       `json:"waiting"`
	Stopped      bool       `json:"stopped"`
	Steps        int        `json:"steps"`
	SimulatedMS  float64    `json:"simulatedMs"`
	Instructions int        `json:"instructions"`
	Timer        int        `json:"timer"`
	Bank         int        `json:"bank"`
	UART         string     `json:"uart"`
	UARTCount    int        `json:"uartCount"`
	SerialArmed  bool       `json:"serialArmed"`
	Dialed       []string   `json:"dialed"`
	Classified   []string   `json:"classified"`
	RTC          *rtcState  `json:"rtc,omitempty"`
	Card         *cardState `json:"card"`
}

type cardState struct {
	ID     string `json:"id"`
	Credit uint16 `json:"credit"`
}

func (l *lab) snapshot() state {
	p, b := l.phone, l.phone.Board
	s := state{
		Running: l.running, Service: l.service, OffHook: b.Chain.OffHook(), Held: l.held, Fault: l.fault,
		LCD: b.LCDLines(), LCDEnabled: b.LCDEnabled, CPU: p.CPU.State(), Waiting: p.CPU.Waiting, Stopped: p.CPU.Stopped,
		Steps: b.Steps, Instructions: p.CPU.Instructions, Timer: b.Timer, Bank: b.Bank(),
		SimulatedMS: float64(b.Steps) * float64(b.TicksPerInstruction) * 1000 / b.EClockHz(),
		UART:        hex.EncodeToString(b.TX), UARTCount: b.EventCounts["uart_tx"],
		SerialArmed: p.Bridge != nil && p.Bridge.Armed, Dialed: append([]string(nil), p.Dialed...),
	}
	for _, c := range p.Classified {
		s.Classified = append(s.Classified, fmt.Sprintf("%s: %s", c.Digits, c.Name()))
	}
	if l.rtcWake {
		s.RTC = l.snapshotRTC()
	}
	if id, credit, inserted := l.card.Status(); inserted {
		s.Card = &cardState{hex.EncodeToString(id[:]), credit}
	}
	return s
}
