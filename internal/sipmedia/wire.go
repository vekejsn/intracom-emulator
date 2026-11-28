// Package sipmedia is an experimental, single-call, direct-LAN SIP/UDP endpoint.
// It intentionally excludes registration, proxies/Record-Route, NAT traversal,
// TCP/TLS/SRTP, re-INVITE and general Internet SIP service.
package sipmedia

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

type message struct {
	first   string
	headers map[string]string
	body    string
}

func parse(data []byte) (message, error) {
	m := message{headers: map[string]string{}}
	if len(data) > 8192 {
		return m, errors.New("SIP datagram exceeds 8 KiB")
	}
	parts := strings.SplitN(string(data), "\r\n\r\n", 2)
	if len(parts) != 2 {
		return m, errors.New("missing SIP header boundary")
	}
	lines := strings.Split(parts[0], "\r\n")
	m.first = lines[0]
	for _, line := range lines[1:] {
		pair := strings.SplitN(line, ":", 2)
		if len(pair) != 2 || strings.TrimSpace(pair[0]) != pair[0] {
			return m, errors.New("malformed SIP header")
		}
		key := strings.ToLower(pair[0])
		switch key {
		case "v":
			key = "via"
		case "f":
			key = "from"
		case "t":
			key = "to"
		case "i":
			key = "call-id"
		case "l":
			key = "content-length"
		case "c":
			key = "content-type"
		case "m":
			key = "contact"
		}
		value := strings.TrimSpace(pair[1])
		if prev, exists := m.headers[key]; exists {
			if key != "via" && key != "record-route" && key != "route" {
				return m, errors.New("duplicate SIP header " + key)
			}
			// Joined so that response() echoes every Via line, in order.
			value = prev + crlf + canonical(key) + ": " + value
		}
		m.headers[key] = value
	}
	for _, key := range []string{"via", "from", "to", "call-id", "cseq", "content-length"} {
		if m.headers[key] == "" {
			return m, errors.New("required SIP header absent")
		}
	}
	n, err := strconv.Atoi(m.headers["content-length"])
	if err != nil || n < 0 || n != len(parts[1]) {
		return m, errors.New("invalid SIP Content-Length")
	}
	fields := strings.Fields(m.first)
	if len(fields) < 3 || (!strings.HasPrefix(m.first, "SIP/2.0 ") && (len(fields) != 3 || fields[2] != "SIP/2.0")) {
		return m, errors.New("invalid SIP start line")
	}
	sequence := strings.Fields(m.headers["cseq"])
	if len(sequence) != 2 {
		return m, errors.New("invalid SIP CSeq")
	}
	if _, err := strconv.ParseUint(sequence[0], 10, 32); err != nil {
		return m, errors.New("invalid SIP sequence number")
	}
	if fields[0] != "SIP/2.0" && sequence[1] != fields[0] {
		return m, errors.New("CSeq method mismatch")
	}
	m.body = parts[1]
	return m, nil
}

const crlf = "\r\n"

func canonical(key string) string {
	switch key {
	case "via":
		return "Via"
	case "record-route":
		return "Record-Route"
	}
	return "Route"
}

func (m message) method() string { return strings.Fields(m.first)[0] }
func response(m message, code int, reason, tag, contact, body string) []byte {
	to := m.headers["to"]
	if tag != "" && !strings.Contains(strings.ToLower(to), ";tag=") {
		to += ";tag=" + tag
	}
	text := fmt.Sprintf("SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n", code, reason, m.headers["via"], m.headers["from"], to, m.headers["call-id"], m.headers["cseq"])
	if contact != "" {
		text += "Contact: <" + contact + ">\r\n"
	}
	if body != "" {
		text += "Content-Type: application/sdp\r\n"
	}
	return []byte(text + fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body))
}

func offer(body, peer, codec string) (*net.UDPAddr, byte, error) {
	wanted := "0"
	if codec == "pcma" {
		wanted = "8"
	}
	auto := codec == "" || codec == "auto"
	ip := ""
	port := 0
	media := 0
	offered := false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if strings.HasPrefix(line, "c=") {
			if len(f) != 3 || f[0] != "c=IN" || f[1] != "IP4" || (peer != "" && f[2] != peer) {
				return nil, 0, errors.New("SDP media must use the configured peer IPv4 address")
			}
			ip = f[2]
		}
		if strings.HasPrefix(line, "m=") {
			media++
			if media > 1 || len(f) < 4 || f[0] != "m=audio" || f[2] != "RTP/AVP" {
				return nil, 0, errors.New("only one G.711 RTP/AVP audio stream is supported")
			}
			var err error
			port, err = strconv.Atoi(f[1])
			if err != nil || port < 1024 || port > 65535 {
				return nil, 0, errors.New("invalid SDP audio port")
			}
			if auto {
				// Prefer PCMU, fall back to PCMA.
				for _, want := range []string{"0", "8"} {
					for _, pt := range f[3:] {
						if pt == want && !offered {
							wanted, offered = want, true
						}
					}
				}
			}
			for _, pt := range f[3:] {
				if pt == wanted {
					offered = true
				}
			}
		}
		if strings.HasPrefix(line, "a=ptime:") && line != "a=ptime:20" {
			return nil, 0, errors.New("direct SIP requires 20ms G.711 packets")
		}
		if line == "a=inactive" || line == "a=sendonly" || line == "a=recvonly" || strings.HasPrefix(line, "a=crypto:") {
			return nil, 0, errors.New("SDP direction/encryption unsupported")
		}
		if strings.HasPrefix(line, "a=rtpmap:"+wanted+" ") {
			expected := "PCMU/8000"
			if wanted == "8" {
				expected = "PCMA/8000"
			}
			if len(f) != 2 || !strings.EqualFold(f[1], expected) {
				return nil, 0, errors.New("invalid static G.711 payload mapping")
			}
		}
	}
	if ip == "" || media != 1 || port == 0 || !offered {
		return nil, 0, errors.New("SDP must offer the selected G.711 codec and a direct media address")
	}
	pt, _ := strconv.Atoi(wanted)
	return &net.UDPAddr{IP: net.ParseIP(ip), Port: port}, byte(pt), nil
}
func sdp(ip string, port int, pt byte, id string) string {
	codec := "PCMU"
	if pt == 8 {
		codec = "PCMA"
	}
	return fmt.Sprintf("v=0\r\no=- %s 1 IN IP4 %s\r\ns=int_manager\r\nc=IN IP4 %s\r\nt=0 0\r\nm=audio %d RTP/AVP %d\r\na=rtpmap:%d %s/8000\r\na=ptime:20\r\na=sendrecv\r\na=silenceSupp:off - - - -\r\na=gpmd:%d vbd=yes\r\n", id, ip, ip, port, pt, pt, codec, pt)
}

type audioPacket struct {
	sequence        uint16
	timestamp, ssrc uint32
	payload         []byte
}

func parseRTP(b []byte, pt byte) (audioPacket, error) {
	p := audioPacket{}
	if len(b) < 12 || b[0]>>6 != 2 || b[1]&127 != pt {
		return p, errors.New("invalid RTP version/payload")
	}
	n := 12 + 4*int(b[0]&15)
	if n > len(b) {
		return p, errors.New("truncated RTP CSRC")
	}
	if b[0]&16 != 0 {
		if n+4 > len(b) {
			return p, errors.New("truncated RTP extension")
		}
		n += 4 + 4*int(binary.BigEndian.Uint16(b[n+2:n+4]))
		if n > len(b) {
			return p, errors.New("truncated RTP extension data")
		}
	}
	end := len(b)
	if b[0]&32 != 0 {
		pad := int(b[len(b)-1])
		if pad == 0 || pad > end-n {
			return p, errors.New("invalid RTP padding")
		}
		end -= pad
	}
	if end-n != 160 {
		return p, errors.New("RTP must contain 160 G.711 samples (20ms)")
	}
	p.sequence = binary.BigEndian.Uint16(b[2:4])
	p.timestamp = binary.BigEndian.Uint32(b[4:8])
	p.ssrc = binary.BigEndian.Uint32(b[8:12])
	p.payload = append([]byte(nil), b[n:end]...)
	return p, nil
}
func rtp(payload []byte, pt byte, sequence uint16, timestamp, ssrc uint32) []byte {
	b := make([]byte, 12+len(payload))
	b[0] = 0x80
	b[1] = pt
	binary.BigEndian.PutUint16(b[2:], sequence)
	binary.BigEndian.PutUint32(b[4:], timestamp)
	binary.BigEndian.PutUint32(b[8:], ssrc)
	copy(b[12:], payload)
	return b
}

// Jitter holds a bounded 60ms reorder window. Missing packets become silence;
// duplicates, stale packets, SSRC changes and timestamp jumps are discarded.
// resyncAfter is how many consecutive unusable packets (about 100 ms) make the
// jitter buffer adopt a new RTP stream.
const resyncAfter = 5

type Jitter struct {
	packets         map[uint16]audioPacket
	next            uint16
	timestamp, ssrc uint32
	started         bool
	ticks           int
	Lost            int
	Resyncs         int
	misfits         int
}

func (j *Jitter) Push(p audioPacket) {
	if !j.started {
		j.started = true
		j.ticks = 0
		j.next = p.sequence
		j.timestamp = p.timestamp
		j.ssrc = p.ssrc
		j.packets = map[uint16]audioPacket{}
	}
	distance := int16(p.sequence - j.next)
	if p.ssrc != j.ssrc || distance < 0 || distance > 8 || p.timestamp != j.timestamp+uint32(distance)*160 {
		// A gateway can legitimately restart the stream (new SSRC, sequence or
		// timestamp jump, e.g. after a re-INVITE). Ignoring it forever would
		// leave the call deaf, so adopt a new stream after a run of misfits.
		if distance >= 0 || p.ssrc != j.ssrc {
			j.misfits++
		}
		if j.misfits >= resyncAfter {
			j.started = false
			j.misfits = 0
			j.Resyncs++
			j.Push(p)
		}
		return
	}
	j.misfits = 0
	j.packets[p.sequence] = p
}
func (j *Jitter) Pop() []byte {
	if !j.started {
		return nil
	}
	j.ticks++
	if j.ticks <= 3 {
		return nil
	}
	p, ok := j.packets[j.next]
	delete(j.packets, j.next)
	j.next++
	j.timestamp += 160
	if !ok {
		j.Lost++
		return nil
	}
	return p.payload
}
