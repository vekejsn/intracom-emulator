package emu

import (
	"bytes"
	"testing"
)

func TestLabCardController(t *testing.T) {
	r := NewCardReader()
	id := [8]byte{0, 0x34, 0x56, 1, 0, 0, 0, 0x78}
	packet := func(kind byte, payload []byte) []byte {
		p := append([]byte{kind, 0x80 | byte(len(payload))}, payload...)
		return append(p, checksum(p))
	}
	expect := func(kind byte, payload []byte) {
		t.Helper()
		if !bytes.Equal(r.Bus.Responses, packet(kind, payload)) {
			t.Fatalf("response %x, want %x", r.Bus.Responses, packet(kind, payload))
		}
		r.Bus.Responses = nil
	}
	if err := r.Insert(id, 100, 100); err != nil {
		t.Fatal(err)
	}
	expect(0x80, id[:])
	r.Bus.OnWrite(packet(0x1e, []byte{0, 0, 100, 0, 0, 0, 0, 0, 0}))
	expect(0x84, nil)
	request := func(op, credit byte) []byte { return packet(0xf, append(append([]byte{op}, id[:]...), 0, credit)) }
	r.Bus.OnWrite(request(4, 0))
	expect(0x82, []byte{0, 100, 0})
	for range 2 {
		r.Bus.OnWrite(request(5, 99))
		expect(0x82, []byte{0, 99, 0})
	}
	r.Bus.OnWrite(request(5, 100))
	bad := request(5, 90)
	bad[len(bad)-1]++
	r.Bus.OnWrite(bad)
	if _, credit, _ := r.Status(); credit != 99 || len(r.Bus.Responses) != 0 {
		t.Fatal("invalid write changed credit or elicited a response")
	}
	if err := r.Remove(); err != nil {
		t.Fatal(err)
	}
	expect(0x80, nil)
	r.Bus.OnWrite(request(4, 0))
	if len(r.Bus.Responses) != 0 {
		t.Fatal("read succeeded without a card")
	}
}
