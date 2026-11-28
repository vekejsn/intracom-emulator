package sipmedia

import (
	"bytes"
	"fmt"
	"testing"
)

func TestSDPRestrictedToDirectG711(t *testing.T) {
	body := sdp("127.0.0.1", 12000, 0, "1")
	if _, pt, err := offer(body, "127.0.0.1", "pcmu"); err != nil || pt != 0 {
		t.Fatal(err)
	}
	if _, _, err := offer(body, "127.0.0.1", "pcma"); err == nil {
		t.Fatal("accepted wrong codec")
	}
	if _, _, err := offer(body, "192.168.1.2", "pcmu"); err == nil {
		t.Fatal("accepted reflected media destination")
	}
	for _, extra := range []string{"a=ptime:30\r\n", "a=inactive\r\n", "m=video 12002 RTP/AVP 96\r\n", "a=rtpmap:0 opus/48000\r\n", "a=crypto:1 something\r\n"} {
		if _, _, err := offer(body+extra, "127.0.0.1", "pcmu"); err == nil {
			t.Fatal("accepted unsupported SDP", extra)
		}
	}
}
func TestRTPBoundsAndJitter(t *testing.T) {
	payload := bytes.Repeat([]byte{255}, 160)
	for _, wire := range [][]byte{nil, make([]byte, 12), rtp(payload[:159], 0, 1, 160, 3), append([]byte{0x90}, make([]byte, 12)...)} {
		if _, err := parseRTP(wire, 0); err == nil {
			t.Fatal("accepted malformed RTP")
		}
	}
	var j Jitter
	push := func(seq uint16, timestamp uint32, value byte) {
		packet, err := parseRTP(rtp(bytes.Repeat([]byte{value}, 160), 0, seq, timestamp, 7), 0)
		if err != nil {
			t.Fatal(err)
		}
		j.Push(packet)
	}
	push(65535, 1000, 1)
	push(1, 1320, 3)
	push(0, 1160, 2)
	for i := 0; i < 3; i++ {
		if j.Pop() != nil {
			t.Fatal("no 60ms preroll")
		}
	}
	for i := byte(1); i <= 3; i++ {
		if got := j.Pop(); len(got) != 160 || got[0] != i {
			t.Fatalf("reorder/wrap %d: %x", i, got)
		}
	}
	push(1, 1320, 9) // stale duplicate
	if j.Pop() != nil || j.Lost != 1 {
		t.Fatal("loss must become silence")
	}
	push(3, 1640, 5)
	if got := j.Pop(); len(got) != 160 || got[0] != 5 {
		t.Fatal("did not recover after loss")
	}
	for n := 0; n < 100; n++ {
		push(uint16(100+n), uint32(n), 0)
	}
	if len(j.packets) > 9 {
		t.Fatal("unbounded jitter queue")
	}
}
func TestSIPParserBounds(t *testing.T) {
	valid := []byte("OPTIONS sip:test@127.0.0.1 SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1\r\nFrom: <sip:a@localhost>;tag=1\r\nTo: <sip:test@localhost>\r\nCall-ID: x\r\nCSeq: 1 OPTIONS\r\nContent-Length: 0\r\n\r\n")
	if _, err := parse(valid); err != nil {
		t.Fatal(err)
	}
	for i, wire := range [][]byte{valid[:len(valid)-3], append(valid, 'x'), bytes.Replace(valid, []byte("Content-Length: 0"), []byte("Content-Length: 0\r\nl: 0"), 1), bytes.Repeat([]byte{'x'}, 8193)} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if _, err := parse(wire); err == nil {
				t.Fatal("accepted malformed SIP")
			}
		})
	}
}

func TestAutoCodecAndAnyPeer(t *testing.T) {
	// A PCMA-only offer from an unknown address is fine with codec=auto, no peer.
	body := sdp("10.1.2.3", 12000, 8, "1")
	_, pt, err := offer(body, "", "auto")
	if err != nil || pt != 8 {
		t.Fatalf("pt=%d err=%v", pt, err)
	}
	// PCMU wins when both are offered.
	both := "v=0\r\no=- 1 1 IN IP4 10.1.2.3\r\ns=-\r\nc=IN IP4 10.1.2.3\r\nt=0 0\r\nm=audio 12000 RTP/AVP 8 0 101\r\na=ptime:20\r\n"
	if _, pt, err = offer(both, "", ""); err != nil || pt != 0 {
		t.Fatalf("pt=%d err=%v", pt, err)
	}
}

func TestProxyViaLinesAreEchoed(t *testing.T) {
	raw := "INVITE sip:x@h SIP/2.0\r\nVia: SIP/2.0/UDP proxy;branch=a\r\nVia: SIP/2.0/UDP ata;branch=b\r\n" +
		"From: <sip:a@h>;tag=1\r\nTo: <sip:x@h>\r\nCall-ID: c\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n"
	m, err := parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	out := string(response(m, 486, "Busy Here", "t", "", ""))
	if !bytes.Contains([]byte(out), []byte("Via: SIP/2.0/UDP proxy;branch=a\r\nVia: SIP/2.0/UDP ata;branch=b\r\n")) {
		t.Fatalf("Via lines not echoed in order:\n%s", out)
	}
	// Other duplicated headers are still refused.
	if _, err := parse([]byte(raw + "")); err != nil {
		t.Fatal(err)
	}
	dup := "INVITE sip:x@h SIP/2.0\r\nVia: v\r\nFrom: f\r\nFrom: g\r\nTo: t\r\nCall-ID: c\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n"
	if _, err := parse([]byte(dup)); err == nil {
		t.Fatal("duplicate From accepted")
	}
}

func TestJitterResyncsToNewStream(t *testing.T) {
	var j Jitter
	payload := bytes.Repeat([]byte{1}, 160)
	for n := 0; n < 5; n++ {
		j.Push(audioPacket{sequence: uint16(n), timestamp: uint32(n * 160), ssrc: 7, payload: payload})
	}
	// Gateway restarts the stream: new SSRC, unrelated sequence and timestamp.
	for n := 0; n < 12; n++ {
		j.Push(audioPacket{sequence: uint16(5000 + n), timestamp: uint32(900000 + n*160), ssrc: 99, payload: payload})
	}
	if j.Resyncs != 1 {
		t.Fatalf("resyncs = %d, want 1", j.Resyncs)
	}
	got := 0
	for i := 0; i < 20; i++ {
		if p := j.Pop(); p != nil {
			got++
		}
	}
	if got == 0 {
		t.Fatal("no audio delivered from the new stream")
	}
}
