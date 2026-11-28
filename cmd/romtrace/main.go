// romtrace boots the emulated phone to the point where it waits for the server
// and prints a checkpoint every 2000 instructions. tools/reftrace.py produces
// the same lines from the Python emulator; the two must match exactly.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"hash/crc32"
	"os"
	"time"

	"intracom_emu/emu"
)

func main() {
	romPath := flag.String("rom", "rom/firmware.bin", "decoded 128 KiB firmware")
	cfgPath := flag.String("config", "rom/configuration.bin", "32 KiB configuration EEPROM image")
	flag.Parse()

	rom, err := os.ReadFile(*romPath)
	check(err)
	cfg, err := os.ReadFile(*cfgPath)
	check(err)
	phone, err := emu.NewPhone(rom, cfg,
		[5]byte{0x01, 0x23, 0x45, 0x67, 0x89},
		[8]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef},
		[8]byte{0x9b, 0xb5, 0x2f, 0x6b, 0x8c, 0x86, 0x0f, 0xdd})
	check(err)

	enc := json.NewEncoder(os.Stdout)
	phone.OnInstruction = func(p *emu.Phone) {
		s := p.CPU.State()
		enc.Encode(map[string]any{
			"i": p.CPU.Instructions, "steps": p.Board.Steps, "pc": s.PC, "bank": p.Board.Bank(),
			"a": s.A, "b": s.B, "x": s.X, "y": s.Y, "sp": s.SP, "ccr": s.CCR, "timer": p.Board.Timer,
			"ram": crc32.ChecksumIEEE(p.Board.RAM[:]), "cfg": crc32.ChecksumIEEE(p.Board.Config.Data),
		})
	}
	start := time.Now()
	runErr := phone.StartMaintenanceCall()
	final := map[string]any{"final": true, "instructions": phone.CPU.Instructions, "steps": phone.Board.Steps,
		"lcd": phone.Board.LCDLines(), "armed": phone.Bridge.Armed, "dialed": phone.Dialed}
	if runErr != nil {
		final["error"] = runErr.Error()
	}
	enc.Encode(final)
	fmt.Fprintf(os.Stderr, "%d instructions in %s\n", phone.CPU.Instructions, time.Since(start).Round(time.Millisecond))
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
