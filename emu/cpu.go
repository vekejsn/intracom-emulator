package emu

import "strings"

// Condition-code bits.
const (
	flagS     = 0x80
	flagXMASK = 0x40
	flagH     = 0x20
	flagI     = 0x10
	flagN     = 8
	flagZ     = 4
	flagV     = 2
	flagC     = 1
)

type addrKind int

const (
	kindNone addrKind = iota
	kindImm8
	kindImm16
	kindRel
	kindDirect
	kindExt
	kindIndX
	kindIndY
	kindPage
	kindBad
)

// decoded is one resolved opcode-table entry.
type decoded struct {
	name   string
	kind   addrKind
	hasMsk bool // an 8-bit bit mask follows the address (bset, bclr, brset, brclr)
	hasRel bool // a branch displacement follows
	page   int  // for kindPage: which prefix table
	isRel  bool // the plain relative mode (branches, bsr)
}

var table [4][256]decoded

func init() {
	for p := range opTables {
		for i, e := range opTables[p] {
			d := decoded{name: e.name}
			if d.name == "brlcr" {
				d.name = "brclr" // typo in the external disassembler table
			}
			m := e.mode
			switch {
			case strings.HasPrefix(m, "PAGE"):
				d.kind, d.page = kindPage, int(m[len(m)-1]-'0')-1
			case m == "EA_IMM8":
				d.kind = kindImm8
			case m == "EA_IMM16":
				d.kind = kindImm16
			case m == "EA_REL":
				d.kind, d.isRel = kindRel, true
			case m == "0":
				d.kind = kindNone
			case strings.HasPrefix(m, "EA_DIRECT"):
				d.kind = kindDirect
			case m == "EA_EXT" || strings.HasPrefix(m, "EA_EXT"):
				d.kind = kindExt
			case strings.Contains(m, "IND_X"):
				d.kind = kindIndX
			case strings.Contains(m, "IND_Y"):
				d.kind = kindIndY
			default:
				d.kind = kindBad
			}
			if d.kind == kindDirect || d.kind == kindExt || d.kind == kindIndX || d.kind == kindIndY {
				d.hasMsk = strings.Contains(m, "IMM8")
				d.hasRel = strings.HasSuffix(m, "_REL")
			}
			table[p][i] = d
		}
	}
}

type CPU struct {
	Board *Board

	A, B, X, Y, SP, PC, CCR int

	Instructions int
	Waiting      bool
	waitStacked  bool
	Stopped      bool
}

func NewCPU(b *Board) *CPU {
	c := &CPU{Board: b, SP: 0x00FF, CCR: flagS | flagXMASK | flagI}
	c.PC = b.Read16(0xFFFE)
	return c
}

func (c *CPU) D() int { return c.A<<8 | c.B }

func (c *CPU) setD(v int) { c.A, c.B = (v>>8)&255, v&255 }

func (c *CPU) flag(mask int, on bool) {
	if on {
		c.CCR |= mask
	} else {
		c.CCR &^= mask
	}
}

func (c *CPU) nz(value, width int) int {
	value &= 1<<width - 1
	c.flag(flagN, value&(1<<(width-1)) != 0)
	c.flag(flagZ, value == 0)
	return value
}

func (c *CPU) logic(value, width int) int {
	c.flag(flagV, false)
	return c.nz(value, width)
}

func (c *CPU) arithmetic(left, right, width int, subtract bool, carry int) int {
	mask := 1<<width - 1
	sign := 1 << (width - 1)
	var raw int
	if subtract {
		raw = left - right - carry
	} else {
		raw = left + right + carry
	}
	result := c.nz(raw, width)
	if subtract {
		c.flag(flagC, raw < 0)
		c.flag(flagV, (left^right)&(left^result)&sign != 0)
	} else {
		c.flag(flagC, raw > mask)
		c.flag(flagV, ^(left^right)&(left^result)&sign != 0)
		if width == 8 {
			c.flag(flagH, (left&15)+(right&15)+carry > 15)
		}
	}
	return result
}

func (c *CPU) fetch8() int {
	v := c.Board.Read8(c.PC)
	c.PC = (c.PC + 1) & 0xFFFF
	return int(v)
}

func (c *CPU) fetch16() int {
	hi := c.fetch8()
	return hi<<8 | c.fetch8()
}

func (c *CPU) push8(v int) {
	c.Board.Write8(c.SP, byte(v))
	c.SP = (c.SP - 1) & 0xFFFF
}

func (c *CPU) pull8() int {
	c.SP = (c.SP + 1) & 0xFFFF
	return int(c.Board.Read8(c.SP))
}

func (c *CPU) push16(v int) {
	c.push8(v & 255)
	c.push8(v >> 8)
}

func (c *CPU) pull16() int {
	hi := c.pull8()
	return hi<<8 | c.pull8()
}

func (c *CPU) stackFrame() {
	c.push16(c.PC)
	c.push16(c.Y)
	c.push16(c.X)
	c.push8(c.A)
	c.push8(c.B)
	c.push8(c.CCR)
}

func (c *CPU) interrupt(vector int) {
	if !c.waitStacked {
		c.stackFrame()
	}
	c.waitStacked = false
	c.Waiting = false
	c.flag(flagI, true)
	if vector == 0xFFF4 {
		c.flag(flagXMASK, true)
	}
	c.PC = c.Board.Read16(vector)
	c.Board.event("interrupt")
}

func (c *CPU) condition(name string) bool {
	n, z, v, cc := c.CCR&flagN != 0, c.CCR&flagZ != 0, c.CCR&flagV != 0, c.CCR&flagC != 0
	switch name {
	case "bra":
		return true
	case "brn":
		return false
	case "bhi":
		return !(cc || z)
	case "bls":
		return cc || z
	case "bcc":
		return !cc
	case "bcs":
		return cc
	case "bne":
		return !z
	case "beq":
		return z
	case "bvc":
		return !v
	case "bvs":
		return v
	case "bpl":
		return !n
	case "bmi":
		return n
	case "bge":
		return n == v
	case "blt":
		return n != v
	case "bgt":
		return !z && n == v
	case "ble":
		return z || n != v
	}
	fail("unknown branch %s", name)
	return false
}

// reg returns a pointer to the register an instruction suffix letter names.
func (c *CPU) reg(r byte) *int {
	switch r {
	case 'a':
		return &c.A
	case 'b':
		return &c.B
	case 'x':
		return &c.X
	case 'y':
		return &c.Y
	}
	fail("bad register %c", r)
	return nil
}

// ErrStopped indicates that the CPU cannot clock while in STOP. No hardware
// wake signal is modeled on this board.
var ErrStopped = &Error{"CPU in STOP; external wake-up is not modeled"}

// Step executes one instruction (or one idle clock while waiting). It panics
// with *Error on an emulation failure; Phone.Advance converts that into an error.
func (c *CPU) Step() {
	b := c.Board
	if c.Stopped {
		panic(ErrStopped)
	}
	if vector := b.PendingInterrupt(); vector != 0 && c.CCR&flagI == 0 {
		c.interrupt(vector)
	}
	if c.Waiting {
		b.Tick()
		return
	}
	start := c.PC
	opcode := c.fetch8()
	d := &table[0][opcode]
	if d.kind == kindPage {
		opcode = c.fetch8()
		d = &table[d.page][opcode]
	}
	name := d.name
	if name == "?" || name == "test" {
		fail("Unsupported/illegal instruction %s at bank %d:$%04X", name, b.Bank(), start)
	}

	address := -1
	value := 0
	mask := 0
	destination := 0
	switch d.kind {
	case kindImm8:
		value = c.fetch8()
	case kindImm16:
		value = c.fetch16()
	case kindRel:
		disp := c.fetch8()
		if disp >= 128 {
			disp -= 256
		}
		destination = (c.PC + disp) & 0xFFFF
	case kindNone:
	case kindDirect:
		address = c.fetch8()
	case kindExt:
		address = c.fetch16()
	case kindIndX:
		address = (c.X + c.fetch8()) & 0xFFFF
	case kindIndY:
		address = (c.Y + c.fetch8()) & 0xFFFF
	default:
		fail("Unsupported mode for %s", name)
	}
	if d.hasMsk {
		mask = c.fetch8()
	}
	if d.hasRel {
		disp := c.fetch8()
		if disp >= 128 {
			disp -= 256
		}
		destination = (c.PC + disp) & 0xFFFF
	}

	operand := func(width int) int {
		if address < 0 {
			return value
		}
		if width == 16 {
			return b.Read16(address)
		}
		return int(b.Read8(address))
	}

	switch name {
	case "brset", "brclr", "bset", "bclr":
		current := int(b.Read8(address))
		switch name {
		case "bset":
			b.Write8(address, byte(current|mask))
		case "bclr":
			b.Write8(address, byte(current&^mask&255))
		case "brset":
			if current&mask == mask {
				c.PC = destination
			}
		default:
			if current&mask == 0 {
				c.PC = destination
			}
		}
	case "bra", "brn", "bhi", "bls", "bcc", "bcs", "bne", "beq", "bvc", "bvs", "bpl", "bmi", "bge", "blt", "bgt", "ble":
		if c.condition(name) {
			c.PC = destination
		}
	case "jsr", "bsr", "jmp":
		if name != "jmp" {
			c.push16(c.PC)
		}
		if name == "bsr" {
			c.PC = destination
		} else {
			c.PC = address
		}
	case "rts":
		c.PC = c.pull16()
	case "rti":
		c.CCR = c.pull8()
		c.B = c.pull8()
		c.A = c.pull8()
		c.X = c.pull16()
		c.Y = c.pull16()
		c.PC = c.pull16()
	case "swi":
		c.interrupt(0xFFF6)
	case "wai":
		c.stackFrame()
		c.waitStacked = true
		c.Waiting = true
	case "stop":
		if c.CCR&flagS == 0 {
			c.Stopped = true
		}
	case "psha", "pshb":
		c.push8(*c.reg(name[3]))
	case "pshx", "pshy":
		c.push16(*c.reg(name[3]))
	case "pula", "pulb":
		*c.reg(name[3]) = c.pull8()
	case "pulx", "puly":
		*c.reg(name[3]) = c.pull16()
	case "inx", "dex", "iny", "dey":
		r := c.reg(name[2])
		if name[0] == 'i' {
			*r = (*r + 1) & 0xFFFF
		} else {
			*r = (*r - 1) & 0xFFFF
		}
		c.flag(flagZ, *r == 0)
	case "ins":
		c.SP = (c.SP + 1) & 0xFFFF
	case "des":
		c.SP = (c.SP - 1) & 0xFFFF
	case "tsx", "tsy":
		*c.reg(name[2]) = (c.SP + 1) & 0xFFFF
	case "txs", "tys":
		c.SP = (*c.reg(name[1]) - 1) & 0xFFFF
	case "abx", "aby":
		r := c.reg(name[2])
		*r = (*r + c.B) & 0xFFFF
	case "xgdx", "xgdy":
		r := c.reg(name[3])
		old := *r
		*r = c.D()
		c.setD(old)
	case "tab":
		c.B = c.logic(c.A, 8)
	case "tba":
		c.A = c.logic(c.B, 8)
	case "tap":
		c.CCR = c.A
	case "tpa":
		c.A = c.CCR
	case "clc":
		c.flag(flagC, false)
	case "sec":
		c.flag(flagC, true)
	case "clv":
		c.flag(flagV, false)
	case "sev":
		c.flag(flagV, true)
	case "cli":
		c.flag(flagI, false)
	case "sei":
		c.flag(flagI, true)
	case "nop":
	case "mul":
		c.setD(c.A * c.B)
		c.flag(flagC, c.B&0x80 != 0)
	case "idiv", "fdiv":
		numerator := c.D()
		if name == "fdiv" {
			numerator <<= 16
		}
		denominator := c.X
		if denominator == 0 {
			c.X = 0xFFFF
			c.flag(flagC, true)
		} else {
			quotient, remainder := numerator/denominator, numerator%denominator
			c.flag(flagC, false)
			c.flag(flagV, name == "fdiv" && quotient > 0xFFFF)
			c.X = quotient & 0xFFFF
			c.setD(remainder)
		}
		c.flag(flagZ, c.X == 0)
	case "daa":
		original := c.A
		adjust := 0
		if original&15 > 9 || c.CCR&flagH != 0 {
			adjust = 6
		}
		if original > 0x99 || c.CCR&flagC != 0 {
			adjust |= 0x60
		}
		c.A = c.nz(original+adjust, 8)
		c.flag(flagC, c.CCR&flagC != 0 || original+adjust > 255)
	case "sba", "cba", "aba":
		result := c.arithmetic(c.A, c.B, 8, name != "aba", 0)
		if name != "cba" {
			c.A = result
		}
	case "ldaa", "ldab", "ldd", "ldx", "ldy", "lds":
		width := 16
		if name == "ldaa" || name == "ldab" {
			width = 8
		}
		v := c.logic(operand(width), width)
		switch name {
		case "ldaa":
			c.A = v
		case "ldab":
			c.B = v
		case "ldd":
			c.setD(v)
		case "ldx":
			c.X = v
		case "ldy":
			c.Y = v
		case "lds":
			c.SP = v
		}
	case "staa", "stab", "std", "stx", "sty", "sts":
		switch name {
		case "staa":
			b.Write8(address, byte(c.logic(c.A, 8)))
		case "stab":
			b.Write8(address, byte(c.logic(c.B, 8)))
		case "std":
			b.Write16(address, c.logic(c.D(), 16))
		case "stx":
			b.Write16(address, c.logic(c.X, 16))
		case "sty":
			b.Write16(address, c.logic(c.Y, 16))
		case "sts":
			b.Write16(address, c.logic(c.SP, 16))
		}
	case "cpx":
		c.arithmetic(c.X, operand(16), 16, true, 0)
	case "cpy":
		c.arithmetic(c.Y, operand(16), 16, true, 0)
	case "cpd":
		c.arithmetic(c.D(), operand(16), 16, true, 0)
	case "suba", "subb", "subd", "sbca", "sbcb", "cmpa", "cmpb", "adda", "addb", "addd", "adca", "adcb":
		reg := name[3]
		width := 8
		if reg == 'd' {
			width = 16
		}
		subtract := strings.HasPrefix(name, "sub") || strings.HasPrefix(name, "sbc") || strings.HasPrefix(name, "cmp")
		carry := 0
		if (strings.HasPrefix(name, "sbc") || strings.HasPrefix(name, "adc")) && c.CCR&flagC != 0 {
			carry = 1
		}
		var left int
		if reg == 'd' {
			left = c.D()
		} else {
			left = *c.reg(reg)
		}
		result := c.arithmetic(left, operand(width), width, subtract, carry)
		if !strings.HasPrefix(name, "cmp") {
			if reg == 'd' {
				c.setD(result)
			} else {
				*c.reg(reg) = result
			}
		}
	case "anda", "andb", "bita", "bitb", "oraa", "orab", "eora", "eorb":
		r := c.reg(name[3])
		left, right := *r, operand(8)
		var result int
		switch {
		case strings.HasPrefix(name, "and") || strings.HasPrefix(name, "bit"):
			result = left & right
		case strings.HasPrefix(name, "or"):
			result = left | right
		default:
			result = left ^ right
		}
		result = c.logic(result, 8)
		if !strings.HasPrefix(name, "bit") {
			*r = result
		}
	default:
		c.unary(name, address, start)
	}
	c.Instructions++
	b.Tick()
}

// unary handles the accumulator, D-register and memory read-modify-write group.
func (c *CPU) unary(name string, address, start int) {
	b := c.Board
	op := name
	var reg byte
	if n := len(name); n > 1 {
		switch name[n-1] {
		case 'a', 'b', 'd':
			switch name[:n-1] {
			case "neg", "com", "lsr", "ror", "asr", "asl", "rol", "dec", "inc", "tst", "clr":
				op, reg = name[:n-1], name[n-1]
			}
		}
	}
	switch op {
	case "neg", "com", "lsr", "ror", "asr", "asl", "rol", "dec", "inc", "tst", "clr":
	default:
		fail("Unimplemented instruction %s at $%04X", name, start)
	}
	width := 8
	if reg == 'd' {
		width = 16
	}
	sign := 1 << (width - 1)
	full := 1<<width - 1

	var original int
	switch reg {
	case 0:
		original = int(b.Read8(address))
	case 'd':
		original = c.D()
	default:
		original = *c.reg(reg)
	}
	oldC := 0
	if c.CCR&flagC != 0 {
		oldC = 1
	}
	var result int
	switch op {
	case "neg":
		result = c.arithmetic(0, original, width, true, 0)
	case "com":
		result = c.logic(original^full, width)
		c.flag(flagC, true)
	case "inc", "dec":
		delta, vAt := 1, sign-1
		if op == "dec" {
			delta, vAt = -1, sign
		}
		result = c.nz(original+delta, width)
		c.flag(flagV, original == vAt)
	case "clr", "tst":
		v := 0
		if op == "tst" {
			v = original
		}
		result = c.logic(v, width)
		c.flag(flagC, false)
	default:
		var outgoing bool
		if op == "asl" || op == "rol" {
			outgoing = original&sign != 0
		} else {
			outgoing = original&1 != 0
		}
		switch op {
		case "asl":
			result = original << 1
		case "rol":
			result = original<<1 | oldC
		case "lsr":
			result = original >> 1
		case "ror":
			result = original >> 1
			if oldC != 0 {
				result |= sign
			}
		default: // asr
			result = original>>1 | original&sign
		}
		result = c.nz(result, width)
		c.flag(flagC, outgoing)
		c.flag(flagV, (c.CCR&flagN != 0) != outgoing)
	}
	if op == "tst" {
		return
	}
	switch reg {
	case 0:
		b.Write8(address, byte(result))
	case 'd':
		c.setD(result)
	default:
		*c.reg(reg) = result
	}
}

// State is a register snapshot.
type State struct {
	A, B, X, Y, SP, PC, CCR int
}

func (c *CPU) State() State {
	return State{c.A, c.B, c.X, c.Y, c.SP, c.PC, c.CCR}
}
