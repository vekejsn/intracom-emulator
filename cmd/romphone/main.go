// romphone boots the Intracom ROM and carries its maintenance call over raw
// TCP or V.23 over SIP. Calls can start from the service menu or RTC schedule.
//
// The phone and the server take turns: after each frame the phone sends, time
// stands still until the server's reply arrives, so the firmware's own timeouts
// never fire because a real network was slower than an emulated clock.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"intracom_emu/emu"
)

func main() {
	var (
		connect    = flag.String("connect", "127.0.0.1:7777", "server's tcp line")
		sip        = flag.String("sip", "", "direct outbound SIP target user@IPv4:port (instead of TCP)")
		sipCodec   = flag.String("sip-codec", "pcmu", "RTP audio codec: pcmu or pcma")
		v23TX      = flag.Int("v23-tx", 75, "phone V.23 transmit rate (75 or 1200)")
		auto       = flag.Bool("auto", false, "let the firmware start one scheduled maintenance call (no service keys)")
		alarmWakes = flag.Int("alarm-wakes", 4, "maximum RTC alarm boots to try with -auto")
		rtcStart   = flag.String("rtc-start", "2026-11-14T10:00:00Z", "initial virtual RTC time for -auto (RFC3339)")
		romPath    = flag.String("rom", "rom/firmware.bin", "decoded 128 KiB firmware")
		cfgPath    = flag.String("config", "rom/configuration.bin", "32 KiB configuration EEPROM image")
		terminal   = flag.String("terminal", "0123456789", "10-digit terminal ID the phone announces")
		key297     = flag.String("key297", "0123456789abcdef", "DES plaintext (parameter 297), 16 hex digits")
		key298     = flag.String("key298", "9bb52f6b8c860fdd", "DES key source (parameter 298), 16 hex digits")
		withFlash  = flag.Bool("flash", false, "attach the two-image flash (needed for dial-plan downloads)")
		seed       = flag.Bool("seed-call", false, "store one synthetic call record for the phone to upload")
		timeout    = flag.Duration("timeout", 2*time.Minute, "real-time limit for the whole call")
		replyWait  = flag.Duration("reply-wait", time.Second, "how long to wait for the server after each frame")
		expect004  = flag.Int("expect004", -1, "check that parameter 004 ends up as this value (-1: unchanged)")
		expectSHA  = flag.String("expect-plan", "", "check that the flash holds a dial plan whose 1024-byte region has this sha256 prefix")
		turnaround = flag.Duration("turnaround", 250*time.Millisecond, "line turnaround: how long after a phone frame the reply starts to arrive (emulated time)")
		saveState  = flag.String("save-state", "", "directory to save the phone's EEPROM (and flash) to when the call ends")
		loadState  = flag.String("state", "", "directory of a phone saved with -save-state: it keeps the settings from its earlier calls")
		verbose    = flag.Bool("v", false, "print every frame")
	)
	flag.Parse()

	rom := mustRead(*romPath)
	var phone *emu.Phone
	var cfg, savedFlash []byte
	var err error
	if *loadState != "" {
		cfg = mustRead(filepath.Join(*loadState, "config.bin"))
		if b, err := os.ReadFile(filepath.Join(*loadState, "flash.bin")); err == nil {
			savedFlash = b
		}
	} else {
		cfg = mustRead(*cfgPath)
		if *seed {
			if cfg, err = emu.SeedCallRecord(rom, cfg); err != nil {
				die("seeding a call record: %v", err)
			}
		}
	}
	started := time.Now()
	res := &result{Frames: map[string]int{}}
	if *auto {
		if *alarmWakes < 1 || *alarmWakes > 1440 {
			die("-alarm-wakes must be 1..1440")
		}
		initial, e := time.Parse(time.RFC3339, *rtcStart)
		check(e)
		if *withFlash && savedFlash == nil {
			f, e := emu.NewFlash(rom, nil)
			check(e)
			savedFlash = f.Data
		}
		phone, err = waitForAutomaticCall(rom, cfg, savedFlash, initial, *alarmWakes, started.Add(*timeout), res)
		if phone == nil {
			check(err)
		}
	} else {
		if *loadState != "" {
			phone, err = emu.NewPhoneFromState(rom, cfg)
		} else {
			tid := mustHex(*terminal, 5, "terminal")
			k297, k298 := mustHex(*key297, 8, "key297"), mustHex(*key298, 8, "key298")
			phone, err = emu.NewPhone(rom, cfg, [5]byte(tid), [8]byte(k297), [8]byte(k298))
		}
		check(err)
		if *withFlash || savedFlash != nil {
			phone.Board.Flash, err = emu.NewFlash(rom, savedFlash)
			check(err)
		}
		phone.Bridge.TokenOnArm = *sip == ""
		err = phone.StartMaintenanceCall()
	}
	phone.ReplyDelayMs = int(turnaround.Milliseconds())
	if err == nil {
		if *sip != "" {
			err = runSIP(phone, *sip, *sipCodec, *v23TX, started.Add(*timeout), *verbose, *auto, res)
		} else {
			conn, e := net.DialTimeout("tcp", *connect, max(time.Millisecond, time.Until(started.Add(*timeout))))
			if e != nil {
				die("cannot reach the server: %v", e)
			}
			defer conn.Close()
			if *auto {
				phone.Bridge.Deliver([]byte{0x06, 0x30}, 5)
			}
			err = run(phone, conn, started, *timeout, *replyWait, *verbose, *auto, res)
		}
	}
	if err != nil {
		res.Error = err.Error()
	}
	if *saveState != "" {
		check(os.MkdirAll(*saveState, 0o755))
		check(os.WriteFile(filepath.Join(*saveState, "config.bin"), phone.Board.Config.Data, 0o644))
		if phone.Board.Flash != nil {
			check(os.WriteFile(filepath.Join(*saveState, "flash.bin"), phone.Board.Flash.Data, 0o644))
		}
	}
	finish(phone, phone.Board.Flash != nil, cfg, *expect004, *expectSHA, started, res)
}

type result struct {
	OK          bool           `json:"ok"`
	Error       string         `json:"error,omitempty"`
	Problems    []string       `json:"problems,omitempty"`
	LCD         [2]string      `json:"lcd"`
	Cleanup     *emu.Cleanup   `json:"cleanup,omitempty"`
	Dialed      []string       `json:"dialed"`
	AlarmWakes  int            `json:"alarm_wakes,omitempty"`
	CallRTC     *time.Time     `json:"call_rtc,omitempty"`
	Instruction int            `json:"instructions"`
	Virtual     float64        `json:"virtual_seconds"`
	Real        float64        `json:"real_seconds"`
	Frames      map[string]int `json:"frames_from_phone"`
	ServerTypes []string       `json:"frames_from_server"`
	Sent, Got   int
	Param004    string   `json:"parameter_004"`
	Flag2076    *int     `json:"eeprom_2076,omitempty"`
	PlanSHA     []string `json:"plan_region_sha256,omitempty"`
}

func run(p *emu.Phone, conn net.Conn, started time.Time, limit, replyWait time.Duration, verbose, automatic bool, res *result) error {
	var parser frameParser
	var inbound []byte
	serverClosed := false
	for {
		if time.Since(started) > limit {
			return fmt.Errorf("gave up after %s of real time", limit)
		}
		out, err := p.Exchange(inbound)
		inbound = nil
		if err != nil {
			return err
		}
		for _, frame := range parser.feed(out) {
			res.Frames[fmt.Sprintf("%02x", frameType(frame))]++
			res.Sent++
			if verbose {
				fmt.Fprintf(os.Stderr, "phone  -> %s\n", hex.EncodeToString(frame))
			}
			if _, err := conn.Write(frame); err != nil {
				return fmt.Errorf("server connection lost: %w", err)
			}
			if t := frameType(frame); t == 0x02 || serverClosed {
				continue // the final frame gets no reply
			}
			data := readReply(conn, replyWait)
			if data == nil {
				serverClosed = true // closed, or nothing to say within the wait
				continue
			}
			res.Got += len(data)
			res.noteServer(data)
			if verbose {
				fmt.Fprintf(os.Stderr, "server -> %s\n", hex.EncodeToString(data))
			}
			inbound = append(inbound, data...)
		}
		if c := p.LastCleanup; c != nil {
			if c.Reason == 5 && c.Phase == 5 && callComplete(p, automatic, res) {
				return nil
			}
			if c.Reason != 5 || c.Phase != 5 {
				return fmt.Errorf("the phone ended the call early: cleanup reason %d, phase %d", c.Reason, c.Phase)
			}
		}
		if p.Board.Steps > 4_000_000_000 {
			return fmt.Errorf("the phone did not finish within the step limit; display %q", p.Board.LCDLines())
		}
	}
}

func callComplete(p *emu.Phone, automatic bool, res *result) bool {
	if automatic {
		return res.Frames["02"] > 0 // automatic calls do not display the service menu's OK
	}
	return strings.HasPrefix(p.Board.LCDLines()[1], "OK")
}

// readReply waits for the server to answer a frame. It returns nil if the
// connection is closed or nothing arrives within the wait.
func readReply(conn net.Conn, wait time.Duration) []byte {
	var data []byte
	buf := make([]byte, 4096)
	conn.SetReadDeadline(time.Now().Add(wait))
	for {
		n, err := conn.Read(buf)
		data = append(data, buf[:n]...)
		if err != nil {
			if len(data) > 0 {
				return data
			}
			return nil
		}
		// A frame may arrive in pieces; take what follows straight away.
		conn.SetReadDeadline(time.Now().Add(3 * time.Millisecond))
	}
}

func (r *result) noteServer(data []byte) {
	var p frameParser
	for _, f := range p.feed(data) {
		r.ServerTypes = append(r.ServerTypes, fmt.Sprintf("%02x", frameType(f)))
	}
}

func finish(p *emu.Phone, flash bool, initial []byte, expect004 int, expectSHA string, started time.Time, res *result) {
	b := p.Board
	res.LCD = b.LCDLines()
	res.Cleanup = p.LastCleanup
	res.Dialed = p.Dialed
	res.Instruction = p.CPU.Instructions
	res.Virtual = float64(b.Steps) * float64(b.TicksPerInstruction) / b.EClockHz()
	res.Real = time.Since(started).Seconds()
	res.Param004 = hex.EncodeToString(b.Config.Data[0x1104:0x1106])

	problem := func(format string, a ...any) { res.Problems = append(res.Problems, fmt.Sprintf(format, a...)) }
	if res.Error != "" {
		problem("%s", res.Error)
	}
	stored := b.Config.Data[0x1104:0x1106]
	if expect004 >= 0 {
		if int(stored[0]) != expect004 || stored[1] != p.Setting[1] {
			problem("parameter 004 holds %x, want first byte %d and second byte %02x", stored, expect004, p.Setting[1])
		}
	} else if stored[0] != p.Setting[0] || stored[1] != p.Setting[1] {
		problem("parameter 004 changed from %x to %x", p.Setting[:], stored)
	}
	if flash && b.Flash != nil {
		v := int(b.Config.Data[0x2076])
		res.Flag2076 = &v
		for half := 0; half < 2; half++ {
			region := b.Flash.Data[half*0x20000+0x400 : half*0x20000+0x800]
			sum := sha256.Sum256(region)
			res.PlanSHA = append(res.PlanSHA, hex.EncodeToString(sum[:]))
		}
		if expectSHA != "" {
			if v != 1 {
				problem("the phone did not enable the downloaded plan: $2076 is %d, want 1", v)
			}
			for half, sum := range res.PlanSHA {
				if !strings.HasPrefix(sum, strings.ToLower(expectSHA)) {
					problem("image half %d holds a plan region with sha256 %s, want prefix %s", half, sum[:12], expectSHA)
				}
			}
		}
	} else if expectSHA != "" {
		problem("-expect-plan needs -flash")
	}
	res.OK = len(res.Problems) == 0

	out, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(out))
	fmt.Fprintf(os.Stderr, "%d instructions, %.1f virtual seconds in %.2f real seconds\n", res.Instruction, res.Virtual, res.Real)
	if !res.OK {
		os.Exit(1)
	}
}

// frameParser splits the phone's byte stream into whole frames. Anything before
// a 0x32 start byte (the phone idles with 0xFF) is dropped.
type frameParser struct{ buf []byte }

func (f *frameParser) feed(data []byte) [][]byte {
	f.buf = append(f.buf, data...)
	var frames [][]byte
	for {
		for len(f.buf) > 0 && f.buf[0] != 0x32 {
			f.buf = f.buf[1:]
		}
		if len(f.buf) < 2 {
			return frames
		}
		size := 2
		if t := f.buf[1]; t != 0x80 && t != 0xA0 && t != 0xC0 {
			if len(f.buf) < 4 {
				return frames
			}
			size = int(f.buf[2])<<8 | int(f.buf[3]) + 1 + 6
		}
		if len(f.buf) < size {
			return frames
		}
		frames = append(frames, append([]byte(nil), f.buf[:size]...))
		f.buf = f.buf[size:]
	}
}

func frameType(frame []byte) byte { return frame[1] }

func mustRead(path string) []byte {
	b, err := os.ReadFile(path)
	check(err)
	return b
}

func mustHex(s string, n int, name string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != n {
		die("%s must be %d hex digits", name, 2*n)
	}
	return b
}

func check(err error) {
	if err != nil {
		die("%v", err)
	}
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "romphone: "+format+"\n", a...)
	os.Exit(2)
}
