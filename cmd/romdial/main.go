// romdial boots a phone the way a customer finds it, keys numbers, and reports
// how the firmware classified each: free, barred, paid, or not a route. Use it on
// a phone as a call left it (-state, saved by romphone -save-state) to see what a
// downloaded dial plan really does; without -state it is the factory phone.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"intracom_emu/emu"
)

func main() {
	romPath := flag.String("rom", "rom/firmware.bin", "decoded 128 KiB firmware")
	cfgPath := flag.String("config", "rom/configuration.bin", "factory EEPROM image, used when -state is not given")
	state := flag.String("state", "", "directory of a phone saved with romphone -save-state (config.bin, flash.bin)")
	numbers := flag.String("numbers", "0800123456,0712345,911,5551234", "numbers to key, comma separated; each gets a fresh boot")
	expect := flag.String("expect", "", "number=result pairs that must hold, e.g. 0800123456=free,0712345=paid1; exit 1 if not")
	verbose := flag.Bool("v", false, "print every classifier answer as the digits go in")
	flag.Parse()

	rom := read(*romPath)
	var cfg, flash []byte
	if *state != "" {
		cfg = read(filepath.Join(*state, "config.bin"))
		if b, err := os.ReadFile(filepath.Join(*state, "flash.bin")); err == nil {
			flash = b
		}
	} else {
		cfg = read(*cfgPath)
	}

	want := map[string]string{}
	for _, pair := range strings.Split(*expect, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(pair), "="); ok {
			want[k] = strings.ReplaceAll(v, " ", "")
		}
	}

	failed := false
	for _, number := range strings.Split(*numbers, ",") {
		number = strings.TrimSpace(number)
		phone, err := emu.NewCustomerPhone(rom, cfg, flash)
		check(err)
		answers, err := phone.Dial(number)
		if err != nil {
			fmt.Printf("%-14s error: %v\n", number, err)
			failed = true
			continue
		}
		result := "no answer"
		if len(answers) > 0 {
			result = answers[len(answers)-1].Name()
		}
		note := ""
		if exp, ok := want[number]; ok && exp != strings.ReplaceAll(result, " ", "") {
			note = fmt.Sprintf("   <- expected %s", exp)
			failed = true
		}
		fmt.Printf("%-14s %s%s\n", number, result, note)
		if *verbose {
			for _, a := range answers {
				fmt.Printf("    after %-12s %s\n", a.Digits, a.Name())
			}
		}
	}
	if failed {
		os.Exit(1)
	}
}

func read(path string) []byte {
	b, err := os.ReadFile(path)
	check(err)
	return b
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "romdial:", err)
		os.Exit(2)
	}
}
