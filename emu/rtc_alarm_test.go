package emu

import (
	"testing"
	"time"
)

func TestDailyAlarmMidnight(t *testing.T) {
	start := time.Date(2026, 11, 14, 23, 59, 59, 0, time.UTC)
	var micros int64
	r := NewRTCAt(func() int64 { return micros }, start)
	r.EnableDailyAlarm()
	r.writeRegisters([]byte{0, 4})
	r.writeRegisters([]byte{8, 0x90, 0x25, 0, 0, 0})
	target := start.Add(1250 * time.Millisecond)
	if next, ok := r.NextAlarm(); !ok || !next.Equal(target) {
		t.Fatalf("next alarm = %v, %v; want %v", next, ok, target)
	}
	micros = 1_249_999
	if asserted, _ := r.AlarmOutput(); asserted {
		t.Fatal("alarm asserted before the boundary")
	}
	micros++
	if asserted, seq := r.AlarmOutput(); !asserted || seq != 1 || r.registers[0] != 6 {
		t.Fatalf("alarm didn't latch at midnight: %t, %d, %02x", asserted, seq, r.registers[0])
	}
	r.writeRegisters([]byte{0, 4})
	r.writeRegisters([]byte{8, 0x10}) // match without interrupt output
	if _, ok := r.NextAlarm(); ok {
		t.Fatal("output-disabled alarm shouldn't schedule a wake")
	}
	r.AdvanceStopped(24 * time.Hour)
	if asserted, seq := r.AlarmOutput(); asserted || seq != 2 || r.registers[0] != 6 {
		t.Fatalf("match without output: %t, %d, %02x", asserted, seq, r.registers[0])
	}
}
