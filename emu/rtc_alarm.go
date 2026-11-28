package emu

import "time"

// EnableDailyAlarm opts into the ROM's daily 24-hour alarm subset.
func (r *RTC) EnableDailyAlarm() {
	r.dailyAlarm = true
	r.alarmCheckedAt = r.now()
}

func (r *RTC) Time() time.Time { return r.now() }

// SetTime sets the virtual RTC calendar without advancing the board.
func (r *RTC) SetTime(t time.Time) {
	r.initial, r.epoch, r.alarmCheckedAt = t, r.seconds(), t
}

// RetainClock copies battery-backed state onto a fresh two-wire slave. The new
// RTC keeps its own clock source (the new board's step counter).
func (r *RTC) RetainClock(old *RTC) {
	old.pollAlarm(old.now())
	r.initial, r.epoch = old.now(), r.seconds()
	r.registers, r.pointer = old.registers, old.pointer
	r.dailyAlarm, r.alarmCheckedAt, r.alarmSequence = old.dailyAlarm, old.alarmCheckedAt, old.alarmSequence
}

// AdvanceStopped advances only the battery-backed clock, not the CPU or bus.
func (r *RTC) AdvanceStopped(elapsed time.Duration) {
	r.initial = r.initial.Add(elapsed)
	r.pollAlarm(r.now())
}

// AlarmOutput reports the active-low output as a logical assertion, together
// with a match sequence used to distinguish new matches from a latched flag.
func (r *RTC) AlarmOutput() (asserted bool, sequence uint64) {
	r.pollAlarm(r.now())
	return r.dailyAlarm && r.registers[0]&6 == 6 && r.registers[8]&0x80 != 0, r.alarmSequence
}

// NextAlarm returns the next future match that could assert the output.
func (r *RTC) NextAlarm() (time.Time, bool) {
	if r.registers[8]&0x80 == 0 {
		return time.Time{}, false
	}
	return r.alarmAfter(r.now())
}

func (r *RTC) alarmAfter(after time.Time) (time.Time, bool) {
	if !r.dailyAlarm || r.registers[0]&0xb4 != 4 || r.registers[8]&0x30 != 0x10 {
		return time.Time{}, false
	}
	for _, v := range r.registers[9:13] {
		if v&15 > 9 || v>>4 > 9 {
			return time.Time{}, false
		}
	}
	cs, sec, min, hour := dec(r.registers[9]), dec(r.registers[10]), dec(r.registers[11]), dec(r.registers[12])
	if sec >= 60 || min >= 60 || hour >= 24 {
		return time.Time{}, false
	}
	match := time.Date(after.Year(), after.Month(), after.Day(), hour, min, sec, cs*int(10*time.Millisecond), after.Location())
	if !match.After(after) {
		match = match.AddDate(0, 0, 1)
	}
	return match, true
}

func (r *RTC) pollAlarm(now time.Time) {
	if !r.dailyAlarm || now.Equal(r.alarmCheckedAt) {
		return
	}
	if match, ok := r.alarmAfter(r.alarmCheckedAt); ok && !match.After(now) {
		r.registers[0] |= 2
		r.alarmSequence++
	}
	r.alarmCheckedAt = now
}
