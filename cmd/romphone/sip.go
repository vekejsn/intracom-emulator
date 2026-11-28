package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"intracom_emu/emu"
	"intracom_emu/internal/sipmedia"
	"intracom_emu/internal/softmodem"
)

func runSIP(p *emu.Phone, target, codec string, rate int, deadline time.Time, verbose, automatic bool, res *result) error {
	txc, rxc := softmodem.Low, softmodem.High
	switch rate {
	case 75:
	case 1200:
		txc, rxc = rxc, txc
	default:
		return fmt.Errorf("-v23-tx must be 75 or 1200")
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	call, err := sipmedia.Dial(ctx, target, codec)
	if err != nil {
		return err
	}
	defer call.Close()

	tx, rx := softmodem.NewTX(txc), softmodem.NewRX(rxc)
	var pcm [160]int16
	var encoded [160]byte
	var outgoing, incoming frameParser
	var endedAt, drainedAt time.Time
	alaw := codec == "pcma"
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	steps := int(p.Board.EClockHz()) / (50 * p.Board.TicksPerInstruction)
	// Strip the opening token and noise from reporting only; the ROM still
	// receives exactly what the demodulator decoded.
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("SIP call did not finish: %w (carrier: %t, framing errors: %d)", ctx.Err(), rx.Carrier, rx.FramingErrors)
		case now := <-tick.C:
			tx.Samples(pcm[:])
			for i, s := range pcm {
				encoded[i] = softmodem.Encode(s, alaw)
			}
			audio, err := call.Tick(encoded[:])
			if err != nil {
				return err
			}
			clear(pcm[:])
			for i, b := range audio {
				pcm[i] = softmodem.Decode(b, alaw)
			}
			data := rx.Samples(pcm[:])
			res.Got += len(data)
			for _, f := range incoming.feed(data) {
				res.ServerTypes = append(res.ServerTypes, fmt.Sprintf("%02x", frameType(f)))
				if verbose {
					fmt.Fprintf(os.Stderr, "server -> %x\n", f)
				}
			}
			if len(data) != 0 {
				// Keep the same UART turnaround as TCP. The peer can finish a
				// fast-channel ACK before the ROM has switched back to receive.
				p.Bridge.Deliver(data, p.ReplyDelayMs)
			}
			if _, err := p.Advance(steps, nil); err != nil && !(automatic && err == emu.ErrStopped && p.LastCleanup != nil) {
				return err
			}
			out := p.Bridge.TakeTX()
			if err := tx.Queue(out); err != nil {
				return err
			}
			for _, f := range outgoing.feed(out) {
				res.Sent++
				res.Frames[fmt.Sprintf("%02x", frameType(f))]++
				if verbose {
					fmt.Fprintf(os.Stderr, "phone  -> %x\n", f)
				}
			}
			if c := p.LastCleanup; c != nil {
				if c.Reason != 5 || c.Phase != 5 {
					return fmt.Errorf("the phone ended the call early: cleanup reason %d, phase %d", c.Reason, c.Phase)
				}
				if !tx.Busy() && callComplete(p, automatic, res) {
					// Give the peer's RTP jitter buffer time to play the final
					// frame before sending BYE, or let the peer hang up first.
					if drainedAt.IsZero() {
						drainedAt = now
					}
					if call.Ended() || now.Sub(drainedAt) >= 250*time.Millisecond {
						return nil
					}
				} else {
					drainedAt = time.Time{}
				}
				if !automatic && call.Ended() && !tx.Busy() {
					// The peer hangs up after the final frame. Let the ROM
					// finish updating the local display without pacing audio.
					ok, err := p.Advance(2_000_000, func() bool {
						return strings.HasPrefix(p.Board.LCDLines()[1], "OK")
					})
					if err != nil {
						return err
					}
					if ok {
						return nil
					}
					return fmt.Errorf("SIP call ended after cleanup but the ROM did not display OK")
				}
			}
			if call.Ended() {
				if endedAt.IsZero() {
					endedAt = now
				} else if now.Sub(endedAt) > time.Second {
					return fmt.Errorf("SIP peer hung up before ROM cleanup")
				}
			}
		}
	}
}
