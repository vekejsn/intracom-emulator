package emu

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// CardReader models the laboratory type-80 card controller, not a physical
// card or its security. The firmware decides whether to accept the card.
type CardReader struct {
	Bus      *TwoWire
	id       [8]byte
	inserted bool
	credit   uint16
	setup    [9]byte
}

func NewCardReader() *CardReader {
	r := &CardReader{Bus: NewEmptyRecordController()}
	fallback := r.Bus.OnWrite
	r.Bus.OnWrite = func(p []byte) {
		if !r.respond(p) {
			fallback(p)
		}
	}
	return r
}

func (r *CardReader) Insert(id [8]byte, credit uint16, nominal int) error {
	if r.inserted {
		return errors.New("remove the current test card first")
	}
	if nominal < 0 || nominal > 0xffffff {
		return errors.New("card nominal must be 0..16777215")
	}
	r.id, r.credit, r.inserted = id, credit, true
	r.setup = [9]byte{byte(nominal >> 16), byte(nominal >> 8), byte(nominal)}
	r.queue(0x80, id[:])
	return nil
}

func (r *CardReader) Remove() error {
	if !r.inserted {
		return errors.New("no test card inserted")
	}
	r.inserted = false
	r.queue(0x80, nil) // candidate no-card notification
	return nil
}

func (r *CardReader) Status() (id [8]byte, credit uint16, inserted bool) {
	return r.id, r.credit, r.inserted
}

func (r *CardReader) queue(kind byte, data []byte) {
	p := append([]byte{kind, 0x80 | byte(len(data))}, data...)
	r.Bus.Queue(append(p, checksum(p)))
}

func (r *CardReader) respond(p []byte) bool {
	if !r.inserted || len(p) < 3 || len(p) != int(p[1]&31)+3 || checksum(p[:len(p)-1]) != p[len(p)-1] {
		return false
	}
	data := p[2 : len(p)-1]
	switch {
	case p[0] == 0x1e && bytes.Equal(data, r.setup[:]):
		r.queue(0x84, nil)
	case p[0] == 0x0f && len(data) == 11 && bytes.Equal(data[1:9], r.id[:]):
		value := binary.BigEndian.Uint16(data[9:])
		switch {
		case data[0] == 4 && value == 0:
		case data[0] == 5 && value <= r.credit:
			r.credit = value
		default:
			return false
		}
		r.queue(0x82, []byte{byte(r.credit >> 8), byte(r.credit), 0})
	default:
		return false
	}
	return true
}
