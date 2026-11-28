package main

import (
	"errors"
	"time"

	"intracom_emu/emu"
)

func (l *lab) configureRTCWake(p *emu.Phone) {
	var previous *emu.RTC
	if l.phone != nil && l.phone != p {
		previous = l.phone.Board.RTC
	}
	p.EnableAlarmWake(previous)
}

func (l *lab) sleepMS(ms int) error {
	if !l.rtcWake || !l.phone.CPU.Stopped {
		return errors.New("sleep_ms requires CPU STOP and RTC wake enabled")
	}
	if l.resumeOnWake {
		return errors.New("pause the sleeping clock before advancing it manually")
	}
	if ms < 1 || ms > 86_400_000 {
		return errors.New("sleep_ms requires 1 to 86400000 ms")
	}
	return l.advanceSleepingRTC(time.Duration(ms) * time.Millisecond)
}

// Advance the RTC up to the requested duration or the first alarm, whichever
// comes first. Do not run the CPU during this interval or consume time past a
// wake. A flag the ROM leaves latched must not cause repeated resets.
func (l *lab) advanceSleepingRTC(elapsed time.Duration) error {
	b := l.phone.Board
	rtc := b.RTC
	asserted, sequence := rtc.AlarmOutput()
	if !asserted || sequence == l.lastAlarm {
		if next, ok := rtc.NextAlarm(); ok {
			elapsed = min(elapsed, next.Sub(rtc.Time()))
		}
		rtc.AdvanceStopped(elapsed)
		asserted, sequence = rtc.AlarmOutput()
	}
	if !asserted || sequence == l.lastAlarm {
		return nil
	}
	// An alarm is not a handset lift. Keep the current hook level and let the
	// retained alarm flag drive scanner input 8 through the actual SPI reads.
	if err := l.wake(b.Chain.OffHook(), l.resumeOnWake); err != nil {
		return err
	}
	l.lastAlarm = sequence
	l.alarmWakes++
	return nil
}

type rtcState struct {
	Time           time.Time  `json:"time"`
	NextAlarm      *time.Time `json:"nextAlarm,omitempty"`
	AlarmAsserted  bool       `json:"alarmAsserted"`
	AlarmWakes     int        `json:"alarmWakes"`
	SleepClockRuns bool       `json:"sleepClockRuns"`
}

func (l *lab) snapshotRTC() *rtcState {
	r := l.phone.Board.RTC
	asserted, seq := r.AlarmOutput()
	s := &rtcState{Time: r.Time(), AlarmAsserted: asserted, AlarmWakes: l.alarmWakes,
		SleepClockRuns: l.phone.CPU.Stopped && l.resumeOnWake}
	if asserted && seq != l.lastAlarm {
		s.NextAlarm = &s.Time
	} else if next, ok := r.NextAlarm(); ok {
		s.NextAlarm = &next
	}
	return s
}
