package main

import (
	"fmt"
	"time"

	"intracom_emu/emu"
)

// waitForAutomaticCall advances a normal on-hook boot, not the service menu.
// Only the RTC advances during STOP. Its alarm wakes a fresh board with the
// same EEPROM, flash and RTC, and asserts the candidate status input to the ROM.
func waitForAutomaticCall(rom, config, flash []byte, initial time.Time, maxWakes int, deadline time.Time, res *result) (*emu.Phone, error) {
	var previous *emu.RTC
	var p *emu.Phone
	var consumed uint64
	for {
		next, err := emu.NewCustomerPhone(rom, config, flash)
		if err != nil {
			return p, err
		}
		p = next
		p.Board.Chain.Handset(false)
		p.EnableAlarmWake(previous)
		rtc := p.Board.RTC
		if previous == nil {
			rtc.SetTime(initial)
		}
		until := func() bool { return p.CPU.Stopped || p.Bridge.Armed }
		// Bound each boot and check the wall-clock deadline between batches.
		const batch = 250_000
		for p.Board.Steps < 60*batch && !until() {
			if !time.Now().Before(deadline) {
				return p, fmt.Errorf("timed out waiting for a scheduled call")
			}
			if _, err := p.Advance(batch, until); err != nil {
				return p, err
			}
		}
		if p.Bridge.Armed && len(p.Dialed) > 0 {
			at := rtc.Time()
			res.CallRTC = &at
			return p, nil
		}
		if !p.CPU.Stopped {
			return p, fmt.Errorf("normal boot neither reached STOP nor dialed a maintenance call; display %q", p.Board.LCDLines())
		}
		if res.AlarmWakes >= maxWakes {
			return p, fmt.Errorf("no maintenance call after %d RTC wakes; check the EEPROM schedule or increase -alarm-wakes", maxWakes)
		}
		asserted, sequence := rtc.AlarmOutput()
		if !asserted || sequence == consumed {
			at, ok := rtc.NextAlarm()
			if !ok {
				return p, fmt.Errorf("firmware entered STOP without a wake alarm; check the EEPROM configuration")
			}
			rtc.AdvanceStopped(at.Sub(rtc.Time()))
			asserted, sequence = rtc.AlarmOutput()
		}
		if !asserted || sequence == consumed {
			return p, fmt.Errorf("RTC alarm did not assert a new wake signal")
		}
		consumed = sequence
		res.AlarmWakes++
		previous, config = rtc, p.Board.Config.Data
		if p.Board.Flash != nil {
			flash = p.Board.Flash.Data
		}
	}
}
