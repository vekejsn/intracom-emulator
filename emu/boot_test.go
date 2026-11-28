package emu

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"testing"
)

type checkpoint struct {
	I, Steps, PC, Bank, A, B, X, Y, SP, CCR, Timer int
	RAM, Cfg                                       uint32
	Final                                          bool
	Instructions                                   int
	LCD                                            []string
	Armed                                          bool
	Dialed                                         []string
}

// The reference results were recorded against one particular firmware image. The
// repository doesn't ship it (see rom/README.md), so tests that need it skip when
// it isn't there, and when it is a different image.
const (
	firmwareSHA256 = "3a5ee3b016a375c08e53798aa4741cd8440a78f6ef6cef9e368b86114e67988f"
	factorySHA256  = "87b8132fb575b413cf18ae68105096c758c22f4c47d324e322e69a43c9b910ce"
)

func load(t *testing.T) (rom, cfg []byte) {
	t.Helper()
	rom, err := os.ReadFile("../rom/firmware.bin")
	if err != nil {
		t.Skip("rom/firmware.bin not present: build it from your own dump with cmd/romprep")
	}
	if sum := sha256.Sum256(rom); hex.EncodeToString(sum[:]) != firmwareSHA256 {
		t.Skip("rom/firmware.bin is a different firmware image than the reference results were recorded with")
	}
	cfg, err = os.ReadFile("../rom/configuration.bin")
	if err != nil {
		t.Skip("rom/configuration.bin not present: cmd/romprep writes it")
	}
	return
}

// The phone must boot, take the service PIN and 935#, and reach the point where
// it waits for the server through exactly the states the Python emulator did:
// registers, timer, RAM and EEPROM checksums every 2000 instructions.
func TestBootMatchesPythonCheckpoints(t *testing.T) {
	fh, err := os.Open("../testdata/boot-reference.jsonl")
	if err != nil {
		t.Skip("no reference trace:", err)
	}
	defer fh.Close()
	var want []checkpoint
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var c checkpoint
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		want = append(want, c)
	}

	rom, cfg := load(t)
	p, err := NewPhone(rom, cfg, [5]byte{1, 0x23, 0x45, 0x67, 0x89},
		[8]byte{1, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}, [8]byte{0x9b, 0xb5, 0x2f, 0x6b, 0x8c, 0x86, 0x0f, 0xdd})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	p.OnInstruction = func(p *Phone) {
		if n >= len(want)-1 {
			t.Fatalf("Go ran past the reference at instruction %d", p.CPU.Instructions)
		}
		w, s := want[n], p.CPU.State()
		got := fmt.Sprint(p.CPU.Instructions, p.Board.Steps, s.PC, p.Board.Bank(), s.A, s.B, s.X, s.Y, s.SP, s.CCR, p.Board.Timer,
			crc32.ChecksumIEEE(p.Board.RAM[:]), crc32.ChecksumIEEE(p.Board.Config.Data))
		exp := fmt.Sprint(w.I, w.Steps, w.PC, w.Bank, w.A, w.B, w.X, w.Y, w.SP, w.CCR, w.Timer, w.RAM, w.Cfg)
		if got != exp {
			t.Fatalf("checkpoint %d (instruction %d) differs\n go %s\n py %s", n, w.I, got, exp)
		}
		n++
	}
	if err := p.StartMaintenanceCall(); err != nil {
		t.Fatal(err)
	}
	final := want[len(want)-1]
	if n != len(want)-1 || p.CPU.Instructions != final.Instructions || p.Board.Steps != final.Steps || !p.Bridge.Armed {
		t.Fatalf("ended after %d checkpoints, %d instructions, %d steps; want %d, %d, %d",
			n, p.CPU.Instructions, p.Board.Steps, len(want)-1, final.Instructions, final.Steps)
	}
	if lcd := p.Board.LCDLines(); lcd[0] != final.LCD[0] || lcd[1] != final.LCD[1] {
		t.Fatalf("display %q, want %q", lcd, final.LCD)
	}
	if len(p.Dialed) != 2 || p.Dialed[0] != final.Dialed[0] || p.Dialed[1] != final.Dialed[1] {
		t.Fatalf("dialed %v, want %v", p.Dialed, final.Dialed)
	}
}
