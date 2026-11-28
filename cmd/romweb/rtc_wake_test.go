package main

import (
	"testing"
	"time"
)

func TestRTCColdBoot(t *testing.T) {
	rom := make([]byte, 0x20000)
	copy(rom[0x1e000:], []byte{0x86, 0x40, 0x06, 0xcf}) // LDAA, TAP, STOP
	copy(rom[0x1fffe:], []byte{0xe0, 0x00})
	l, err := newLab(rom, make([]byte, 0x8000), false, true)
	if err != nil {
		t.Fatal(err)
	}
	l.rtcWake = true
	l.configureRTCWake(l.phone)
	b := l.phone.Board
	b.Chain.Handset(false)
	b.Config.Data[5], b.Flash.Data[7] = 21, 42
	b.RTC.OnWrite([]byte{0, 4})
	b.RTC.OnWrite([]byte{8, 0x90, 0, 1, 0, 0x10}) // 10:00:01
	l.advance(10)
	before := l.snapshot()
	if !before.Stopped || before.RTC.NextAlarm == nil {
		t.Fatalf("missing STOP or alarm: %+v", before)
	}
	if err := l.apply(command{Action: "sleep_ms", MS: 100}); err != nil {
		t.Fatal(err)
	}
	next := l.snapshot()
	if next.CPU != before.CPU || next.Steps != before.Steps || next.Timer != before.Timer ||
		!next.RTC.Time.Equal(before.RTC.Time.Add(100*time.Millisecond)) {
		t.Fatalf("only RTC should advance in STOP: %+v", next)
	}
	if err := l.apply(command{Action: "sleep_ms", MS: 5000}); err != nil {
		t.Fatal(err)
	}
	woke := l.snapshot()
	b = l.phone.Board
	if woke.Stopped || woke.Running || woke.OffHook || woke.Steps != 0 || woke.CPU.PC != 0xe000 ||
		woke.RTC.AlarmWakes != 1 || !woke.RTC.AlarmAsserted || !woke.RTC.Time.Equal(*before.RTC.NextAlarm) ||
		b.Config.Data[5] != 21 || b.Flash.Data[7] != 42 {
		t.Fatalf("bad alarm cold boot: %+v", woke)
	}
	readInput8 := func() byte {
		b.Chain.Begin()
		b.Write8(0x2a, 0)
		return b.Read8(0x2a) & 1
	}
	if readInput8() != 0 {
		t.Fatal("alarm didn't pull scanner input 8 low at boot")
	}
	l.advance(10) // synthetic ROM goes back to STOP without clearing flag
	if err := l.apply(command{Action: "sleep_ms", MS: 20}); err != nil {
		t.Fatal(err)
	}
	if s := l.snapshot(); !s.Stopped || s.RTC.AlarmWakes != 1 {
		t.Fatalf("latched flag woke the CPU twice: %+v", s)
	}
	b.RTC.OnWrite([]byte{0, 4})
	if readInput8() != 1 {
		t.Fatal("clearing the alarm flag didn't release scanner input 8")
	}
}
