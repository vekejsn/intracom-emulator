package emu

import (
	"fmt"
	"time"
)

// Classification is one answer from the ROM's number classifier: the digits
// typed so far and the category it settled on (or had not yet).
type Classification struct {
	Digits string
	Code   int
}

// Name renders the classifier's result code.
func (c Classification) Name() string { return CategoryName(c.Code) }

// CategoryName says what a classifier result means: free, barred, paid
// category 0 to 9, or one of the two not-a-route answers.
func CategoryName(code int) string {
	switch {
	case code == CategoryFree:
		return "free"
	case code == CategoryBarred:
		return "barred"
	case code >= 0 && code <= 9:
		return fmt.Sprintf("paid %d", code)
	case code == 0xFF:
		return "undecided"
	case code == 0xAA:
		return "no route"
	}
	return fmt.Sprintf("unknown %#x", code)
}

// NewCustomerPhone builds a phone as a customer finds it: a normal reset, the
// handset input held low (candidate pin: scanner input 3), no card reader, the
// clock at 2026-11-14 10:00. image is the EEPROM as a call left it, and flash,
// if given, the flash images (they hold any downloaded dial plan). It mirrors
// the Python customer_call_probe.
func NewCustomerPhone(rom, image, flash []byte) (*Phone, error) {
	p, err := NewPhoneFromState(rom, image)
	if err != nil {
		return nil, err
	}
	b := p.Board
	b.Chain.Handset(true)
	b.Chain.ServiceSwitch(false)
	b.Codec, b.Peer, p.Bridge = nil, nil, nil
	b.RTC = NewRTCAt(func() int64 {
		return int64(b.Steps) * int64(b.TicksPerInstruction) * 1_000_000 / int64(b.EClockHz())
	}, time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC))
	if flash != nil {
		if b.Flash, err = NewFlash(rom, flash); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Dial lets the phone settle, then keys the number one digit at a time, and
// returns every answer the classifier gave while the digits went in.
func (p *Phone) Dial(number string) ([]Classification, error) {
	if p.Board.Steps < 1_500_000 {
		if _, err := p.Advance(1_500_000-p.Board.Steps, nil); err != nil {
			return nil, err
		}
	}
	first := len(p.Classified)
	if err := p.TypeKeys(number); err != nil {
		return nil, err
	}
	if _, err := p.Advance(200_000, nil); err != nil {
		return nil, err
	}
	return append([]Classification(nil), p.Classified[first:]...), nil
}

// The classifier's codes for a free number and a barred one; paid categories
// are 0 to 9 as the ROM counts them.
const (
	CategoryFree   = 0x20
	CategoryBarred = 0x10
)
