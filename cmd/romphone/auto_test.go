package main

import (
	"strings"
	"testing"
	"time"
)

func TestAutomaticStopWithoutAlarm(t *testing.T) {
	rom := make([]byte, 0x20000)
	copy(rom[0x1e000:], []byte{0x86, 0x40, 0x06, 0xcf}) // LDAA, TAP, STOP
	copy(rom[0x1fffe:], []byte{0xe0, 0x00})
	res := new(result)
	p, err := waitForAutomaticCall(rom, make([]byte, 0x8000), nil, time.Now(), 4, time.Now().Add(time.Second), res)
	if err == nil || !strings.Contains(err.Error(), "STOP without a wake alarm") {
		t.Fatalf("expected missing alarm diagnostic, got %v", err)
	}
	if p == nil || !p.CPU.Stopped || p.Board.Chain.OffHook() || res.AlarmWakes != 0 || res.CallRTC != nil {
		t.Fatal("automatic call should stop on-hook without claiming a wake or call")
	}
}
