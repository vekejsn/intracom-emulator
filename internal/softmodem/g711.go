package softmodem

// ITU G.711 companding. These routines operate on signed linear 16-bit PCM.
func Encode(sample int16, alaw bool) byte {
	x := int(sample)
	if alaw {
		sign := 0x80
		if x < 0 {
			sign = 0
			x = -x - 1
		}
		if x > 32767 {
			x = 32767
		}
		v := x >> 4
		if x >= 256 {
			e := 7
			for mask := 0x4000; x&mask == 0 && e > 1; mask >>= 1 {
				e--
			}
			v = e<<4 | (x>>(e+3))&15
		}
		return byte(v|sign) ^ 0x55
	}
	sign := 0
	if x < 0 {
		sign = 0x80
		x = -x
	}
	if x > 32635 {
		x = 32635
	}
	x += 132
	e := 7
	for mask := 0x4000; x&mask == 0 && e > 0; mask >>= 1 {
		e--
	}
	return ^byte(sign | e<<4 | (x>>(e+3))&15)
}
func Decode(value byte, alaw bool) int16 {
	v := int(value)
	if alaw {
		v ^= 0x55
		e := (v >> 4) & 7
		m := v & 15
		x := (m << 4) + 8
		if e > 0 {
			x = ((m << 4) + 264) << (e - 1)
		}
		if v&128 == 0 {
			x = -x
		}
		return int16(x)
	}
	v = (^v) & 255
	x := (((v & 15) << 3) + 132) << ((v >> 4) & 7)
	x -= 132
	if v&128 != 0 {
		x = -x
	}
	return int16(x)
}
