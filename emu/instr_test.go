package emu

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"testing"
)

// splitmix64, identical to tools/instrfuzz.py, so a case needs only its seed.
func splitmix(state *uint64) uint64 {
	*state += 0x9E3779B97F4A7C15
	z := *state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

type instrCase struct {
	Seed int64  `json:"seed"`
	Code string `json:"code"`
	A, B int
	X, Y int
	SP   int
	CCR  int
	Err  bool `json:"err"`
	Res  *struct {
		A, B, X, Y, SP, PC, CCR int
		N, Steps, Timer         int
		Waiting, Stopped        bool
		Wstack                  bool
		RAM                     uint32 `json:"ram"`
	} `json:"res"`
}

// Every opcode, with random registers, flags and memory, must leave the Go CPU
// in exactly the state the Python emulator reaches.
func TestEveryInstructionMatchesPython(t *testing.T) {
	fh, err := os.Open("../testdata/instruction-cases.jsonl")
	if err != nil {
		t.Skip("no reference cases:", err)
	}
	defer fh.Close()

	b, _ := NewBoard(make([]byte, 0x20000), nil)
	b.Config, b.Chain = nil, nil // the plain board: no configuration memory, no keypad chain
	cpu := NewCPU(b)

	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	cases, bad := 0, 0
	byPrefix := map[string]int{}
	for sc.Scan() {
		var c instrCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		code, _ := hex.DecodeString(c.Code)
		for i := range b.RAM {
			b.RAM[i] = 0
		}
		state := uint64(c.Seed)
		for i := 0; i < 0x1000; i++ {
			b.RAM[0x1000+i] = byte(splitmix(&state))
		}
		copy(b.RAM[0x1000:], code)
		b.Steps, b.Timer, b.timerRemainder = 0, 0, 0
		b.External[0x80] = 0
		cpu.A, cpu.B, cpu.X, cpu.Y, cpu.SP, cpu.CCR = c.A, c.B, c.X, c.Y, c.SP, c.CCR
		cpu.PC, cpu.Instructions = 0x1000, 0
		cpu.Waiting, cpu.waitStacked, cpu.Stopped = false, false, false

		var stepErr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					e, ok := r.(*Error)
					if !ok {
						panic(r)
					}
					stepErr = e
				}
			}()
			cpu.Step()
		}()
		cases++
		if c.Err {
			if stepErr == nil {
				bad++
				t.Errorf("case %d code %s: Python raised an error, Go did not", cases, c.Code)
			}
			continue
		}
		if stepErr != nil {
			bad++
			t.Errorf("case %d code %s: Go failed: %v", cases, c.Code, stepErr)
			continue
		}
		r := c.Res
		got := fmt.Sprint(cpu.A, cpu.B, cpu.X, cpu.Y, cpu.SP, cpu.PC, cpu.CCR, cpu.Instructions, b.Steps, b.Timer,
			cpu.Waiting, cpu.Stopped, cpu.waitStacked, crc32.ChecksumIEEE(b.RAM[0x40:]))
		want := fmt.Sprint(r.A, r.B, r.X, r.Y, r.SP, r.PC, r.CCR, r.N, r.Steps, r.Timer, r.Waiting, r.Stopped, r.Wstack, r.RAM)
		if got != want {
			bad++
			if bad <= 15 {
				t.Errorf("case %d code %s\n regs before a=%02x b=%02x x=%04x y=%04x sp=%04x ccr=%02x\n  go  %s\n  py  %s",
					cases, c.Code, c.A, c.B, c.X, c.Y, c.SP, c.CCR, got, want)
			}
			byPrefix[c.Code[:2]]++
		}
	}
	if cases < 20000 {
		t.Fatalf("only %d cases replayed", cases)
	}
	t.Logf("%d instruction cases, %d differences", cases, bad)
	if bad > 0 {
		t.Fatalf("%d of %d cases differ from the Python emulator; first bytes: %v", bad, cases, byPrefix)
	}
}
