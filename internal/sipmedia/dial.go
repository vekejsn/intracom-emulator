package sipmedia

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Outbound is one direct SIP/UDP call to an explicitly selected IPv4 peer.
// It does not follow redirects, registration, proxies or alternate media IPs.
type Outbound struct {
	signal, media                      *net.UDPConn
	peer                               *net.UDPAddr
	uri, from, to, contact, id, branch string
	ack                                []byte
	pt                                 byte
	seq                                uint16
	ts, ssrc                           uint32
	jitter                             Jitter
	ended                              bool
	signals                            chan message
	audio                              chan audioPacket
}

func Dial(ctx context.Context, target, codec string) (_ *Outbound, err error) {
	user, addr, ok := strings.Cut(strings.TrimPrefix(target, "sip:"), "@")
	host, port, splitErr := net.SplitHostPort(addr)
	n, portErr := strconv.Atoi(port)
	ip := net.ParseIP(host).To4()
	if !ok || user == "" || strings.ContainsAny(user, " \t\r\n@;<>:/?#%") || splitErr != nil || ip == nil || portErr != nil || n < 1 || n > 65535 {
		return nil, errors.New("SIP target must be user@IPv4:port")
	}
	var pt byte
	switch codec {
	case "pcmu":
	case "pcma":
		pt = 8
	default:
		return nil, errors.New("SIP codec must be pcmu or pcma")
	}
	sig, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: ip, Port: n})
	if err != nil {
		return nil, err
	}
	local := sig.LocalAddr().(*net.UDPAddr)
	media, err := net.ListenUDP("udp4", &net.UDPAddr{IP: local.IP})
	if err != nil {
		sig.Close()
		return nil, err
	}
	defer func() {
		if err != nil {
			sig.Close()
			media.Close()
		}
	}()
	var seed [26]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, err
	}
	id, tag := hex.EncodeToString(seed[:8]), hex.EncodeToString(seed[8:16])
	c := &Outbound{signal: sig, media: media, pt: pt, uri: "sip:" + user + "@" + addr, id: id,
		contact: "<sip:romphone@" + local.String() + ">", branch: "z9hG4bK" + id,
		seq: binary.BigEndian.Uint16(seed[16:]), ts: binary.BigEndian.Uint32(seed[18:]), ssrc: binary.BigEndian.Uint32(seed[22:])}
	c.from, c.to = c.contact+";tag="+tag, "<"+c.uri+">"
	invite := c.request("INVITE", 1, c.branch, sdp(local.IP.String(), media.LocalAddr().(*net.UDPAddr).Port, pt, "1"))
	deadline := time.Now().Add(15 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	var buf [8193]byte
	nextSend, delay := time.Time{}, 500*time.Millisecond
	provisional := false
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !provisional && !time.Now().Before(nextSend) {
			if _, err := sig.Write(invite); err != nil {
				return nil, err
			}
			nextSend = time.Now().Add(delay)
			delay = min(2*delay, 4*time.Second)
		}
		sig.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := sig.Read(buf[:])
		if timeout(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		m, err := parse(buf[:n])
		if err != nil || !c.inviteReply(m) {
			continue
		}
		code, _ := strconv.Atoi(strings.Fields(m.first)[1])
		if code < 100 || code > 699 {
			continue
		}
		if code < 200 {
			provisional = true
			continue
		}
		c.to = m.headers["to"]
		if code >= 300 {
			sig.Write(c.request("ACK", 1, c.branch, ""))
			return nil, fmt.Errorf("SIP INVITE rejected: %s", m.first)
		}
		// Use the successful Contact as the dialog URI, never as a network address.
		if contact := m.headers["contact"]; strings.HasPrefix(contact, "<sip:") && strings.HasSuffix(contact, ">") && !strings.ContainsAny(contact[1:len(contact)-1], " \t\r\n<>") {
			c.uri = contact[1 : len(contact)-1]
		}
		c.ack = c.request("ACK", 1, c.branch+"ack", "")
		if _, err := sig.Write(c.ack); err != nil {
			return nil, err
		}
		if code != 200 || !strings.Contains(c.to, ";tag=") || m.headers["record-route"] != "" || !strings.EqualFold(m.headers["content-type"], "application/sdp") {
			c.Close()
			return nil, errors.New("unsupported SIP answer; use a direct G.711 peer")
		}
		c.peer, _, err = offer(m.body, ip.String(), codec)
		if err != nil {
			c.Close()
			return nil, err
		}
		c.startReaders()
		return c, nil
	}
	// Cancel a pending INVITE so the peer can release the unanswered call.
	sig.Write(c.request("CANCEL", 1, c.branch, ""))
	return nil, errors.New("SIP INVITE timed out")
}

func timeout(err error) bool { var e net.Error; return errors.As(err, &e) && e.Timeout() }

func (c *Outbound) request(method string, seq int, branch, body string) []byte {
	head := fmt.Sprintf("%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=%s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\nContact: %s\r\n", method, c.uri, c.signal.LocalAddr(), branch, c.from, c.to, c.id, seq, method, c.contact)
	if body != "" {
		head += "Content-Type: application/sdp\r\n"
	}
	return []byte(head + fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body))
}

func (c *Outbound) inviteReply(m message) bool {
	return m.method() == "SIP/2.0" && m.headers["call-id"] == c.id && m.headers["cseq"] == "1 INVITE" && m.headers["from"] == c.from && strings.Contains(m.headers["via"], ";branch="+c.branch)
}

func (c *Outbound) startReaders() {
	c.signals = make(chan message, 16)
	c.audio = make(chan audioPacket, 32)
	c.signal.SetReadDeadline(time.Time{})
	go func() {
		var buf [8193]byte
		for {
			n, err := c.signal.Read(buf[:])
			if err != nil {
				return
			}
			if m, err := parse(buf[:n]); err == nil {
				select {
				case c.signals <- m:
				default:
				}
			}
		}
	}()
	go func() {
		var buf [2048]byte
		for {
			n, from, err := c.media.ReadFromUDP(buf[:])
			if err != nil {
				return
			}
			if !from.IP.Equal(c.peer.IP) || from.Port != c.peer.Port {
				continue
			}
			if p, err := parseRTP(buf[:n], c.pt); err == nil {
				select {
				case c.audio <- p:
				default:
				}
			}
		}
	}()
}

// Tick sends and reads one 20 ms media interval; missing audio is nil.
func (c *Outbound) Tick(payload []byte) ([]byte, error) {
signals:
	for i := 0; i < 8; i++ {
		var m message
		select {
		case m = <-c.signals:
		default:
			break signals
		}
		if c.inviteReply(m) && strings.HasPrefix(m.first, "SIP/2.0 200 ") {
			c.signal.Write(c.ack)
		}
		if m.method() == "BYE" && m.headers["call-id"] == c.id && m.headers["from"] == c.to && m.headers["to"] == c.from {
			c.ended = true
			c.signal.Write(response(m, 200, "OK", "", "", ""))
		}
	}
	if !c.ended {
		if _, err := c.media.WriteToUDP(rtp(payload, c.pt, c.seq, c.ts, c.ssrc), c.peer); err != nil {
			return nil, err
		}
		c.seq++
		c.ts += 160
	}
audio:
	for i := 0; i < 12; i++ {
		select {
		case p := <-c.audio:
			c.jitter.Push(p)
		default:
			break audio
		}
	}
	return c.jitter.Pop(), nil
}

func (c *Outbound) Ended() bool { return c.ended }

func (c *Outbound) Close() {
	if !c.ended {
		c.signal.Write(c.request("BYE", 2, c.branch+"bye", ""))
		c.ended = true
	}
	c.signal.Close()
	c.media.Close()
}
