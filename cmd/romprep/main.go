// romprep makes the two files the emulator needs from a raw dump of the
// phone's firmware chip:
//
//	rom/firmware.bin       the 128 KiB image the CPU executes
//	rom/configuration.bin  the EEPROM as the firmware initialises it on first boot
//
// Neither file ships with the emulator. You bring your own dump.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"intracom_emu/emu"
)

func main() {
	dump := flag.String("dump", "", "raw dump of the firmware chip (128 KiB, or 256 KiB mirrored)")
	out := flag.String("out", "rom", "folder to write firmware.bin and configuration.bin into")
	flag.Parse()
	if *dump == "" {
		fmt.Fprintln(os.Stderr, "usage: romprep -dump <raw dump> [-out rom]")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*dump)
	check(err)
	rom, err := emu.DecodeDump(raw)
	check(err)
	fmt.Printf("firmware.bin       %d bytes  sha256 %s\n", len(rom), sum(rom))

	fmt.Println("booting the firmware once on an erased EEPROM to initialise it...")
	cfg, n, err := emu.FactoryConfiguration(rom)
	check(err)
	fmt.Printf("configuration.bin  %d bytes  sha256 %s  (%d instructions)\n", len(cfg), sum(cfg), n)

	check(os.MkdirAll(*out, 0o755))
	check(os.WriteFile(filepath.Join(*out, "firmware.bin"), rom, 0o644))
	check(os.WriteFile(filepath.Join(*out, "configuration.bin"), cfg, 0o644))
	fmt.Println("written to", *out)
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "romprep:", err)
		os.Exit(1)
	}
}
