package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testHost = "127.0.0.1:8765"

func request(h http.Handler, method, path, body, host, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDashboard(t *testing.T) {
	rom := make([]byte, 0x20000)
	// Reset into a two-byte BRA-to-self loop in common ROM.
	copy(rom[0x1e000:], []byte{0x20, 0xfe})
	copy(rom[0x1fffe:], []byte{0xe0, 0x00})
	config := make([]byte, 0x8000)
	l, err := newLab(rom, config, false, true)
	if err != nil {
		t.Fatal(err)
	}
	h := l.handler(testHost)
	for _, path := range []string{"/", "/app.js", "/style.css", "/openapi.json"} {
		if w := request(h, "GET", path, "", testHost, ""); w.Code != http.StatusOK || w.Body.Len() == 0 {
			t.Fatalf("asset %s: status %d", path, w.Code)
		}
	}
	decode := func(w *httptest.ResponseRecorder) state {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		var s state
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	call := func(body string) state {
		t.Helper()
		return decode(request(h, "POST", "/api/command", body, testHost, "http://"+testHost))
	}
	initial := decode(request(h, "GET", "/api/state", "", testHost, ""))
	if initial.Running || initial.CPU.PC != 0xe000 || initial.Steps != 0 {
		t.Fatalf("initial: %+v", initial)
	}
	if s := call(`{"action":"step","steps":10}`); s.Steps != 10 || s.Fault != "" {
		t.Fatalf("step: %+v", s)
	}
	if s := call(`{"action":"type","keys":"1#"}`); s.Steps != 100010 || s.Held != "" || s.Fault != "" {
		t.Fatalf("type: %+v", s)
	}
	if s := call(`{"action":"run"}`); !s.Running {
		t.Fatalf("run: %+v", s)
	}
	l.tick()
	if s := call(`{"action":"pause"}`); s.Running || s.Steps != 100010+runBatch {
		t.Fatalf("pause: %+v", s)
	}
	if s := call(`{"action":"handset","offHook":false}`); s.OffHook || l.phone.Board.Chain.Inputs[1]&8 == 0 {
		t.Fatalf("handset: %+v", s)
	}
	if s := call(`{"action":"run_ms","ms":20}`); s.Running || s.Steps != 105010+runBatch || s.SimulatedMS != 620.04 {
		t.Fatalf("bounded run: %+v", s)
	}
	if s := call(`{"action":"key","keys":"1","pressed":true}`); s.Held != "1" {
		t.Fatalf("key: %+v", s)
	}
	l.phone.Board.Config.Data[5] = 0x73
	l.phone.Board.Flash.Data[5] = 0x31
	if s := call(`{"action":"reset","service":true}`); !s.Service || s.Running || s.Steps != 0 || s.Held != "" {
		t.Fatalf("reset: %+v", s)
	}
	if l.phone.Board.Chain.Inputs[1]&4 != 0 || l.phone.Board.Config.Data[5] != 0x73 || l.phone.Board.Flash.Data[5] != 0x31 || config[5] != 0 {
		t.Fatal("reset didn't apply service contact or preserve the working NVM copies")
	}
	if s := call(`{"action":"tap","keys":"1"}`); s.Running || s.Steps != 50000 || s.Held != "" || s.Fault != "" {
		t.Fatalf("tap while paused: %+v", s)
	}
	call(`{"action":"run"}`)
	if s := call(`{"action":"tap","keys":"1"}`); !s.Running || s.Steps != 100000 || s.Held != "" || s.Fault != "" {
		t.Fatalf("tap while running: %+v", s)
	}
}

func TestCommandValidation(t *testing.T) {
	l, err := newLab(make([]byte, 0x20000), make([]byte, 0x8000), false, false)
	if err != nil {
		t.Fatal(err)
	}
	h := l.handler(testHost)
	for _, tc := range []struct {
		body, host, origin string
		status             int
	}{
		{`{"action":"run"}`, "other.local", "", 403},
		{`{"action":"run"}`, testHost, "http://other.local", 403},
		{`{"action":"run"} {}`, testHost, "", 400},
		{`{"action":"step","steps":200001}`, testHost, "", 400},
		{`{"action":"type","keys":"1x"}`, testHost, "", 400},
		{`{"action":"key","keys":"1"}`, testHost, "", 400},
		{`{"action":"tap","keys":"12"}`, testHost, "", 400},
		{`{"action":"run_ms","ms":10001}`, testHost, "", 400},
		{`{"action":"handset"}`, testHost, "", 400},
	} {
		w := request(h, "POST", "/api/command", tc.body, tc.host, tc.origin)
		if w.Code != tc.status {
			t.Errorf("%s from %s, %s: status %d, want %d", tc.body, tc.host, tc.origin, w.Code, tc.status)
		}
	}
	if s := l.snapshot(); s.Running || s.Steps != 0 || s.Held != "" {
		t.Fatalf("rejected commands changed state: %+v", s)
	}
}

func TestCheckpoint(t *testing.T) {
	l, err := newLab(make([]byte, 0x20000), make([]byte, 0x8000), true, true)
	if err != nil {
		t.Fatal(err)
	}
	h := l.handler(testHost)
	l.phone.Board.Config.Data[5], l.phone.Board.Flash.Data[7] = 21, 42
	w := request(h, "GET", "/api/nvm", "", testHost, "")
	if w.Code != 200 || w.Header().Get("Content-Disposition") == "" {
		t.Fatalf("export: %d", w.Code)
	}
	data := w.Body.String()
	l.phone.Board.Config.Data[5], l.phone.Board.Flash.Data[7] = 1, 2
	l.running = true
	if w := request(h, "PUT", "/api/nvm", data, testHost, ""); w.Code != 409 {
		t.Fatalf("restore while running: %d", w.Code)
	}
	l.running = false
	wrong := strings.Replace(data, l.romHash, strings.Repeat("f", 64), 1)
	if w := request(h, "PUT", "/api/nvm", wrong, testHost, ""); w.Code != 400 || l.phone.Board.Config.Data[5] != 1 {
		t.Fatalf("wrong ROM: %d", w.Code)
	}
	l.phone.Board.Steps = 100
	if w := request(h, "PUT", "/api/nvm", data, testHost, ""); w.Code != 200 {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if l.phone.Board.Config.Data[5] != 21 || l.phone.Board.Flash.Data[7] != 42 || l.phone.Board.Steps != 0 || !l.service {
		t.Fatal("restore must reload both images, reset the CPU and keep the current profile")
	}
}

func TestStopIsSleep(t *testing.T) {
	rom := make([]byte, 0x20000)
	// LDAA #$40; TAP clears STOP-disable; then STOP.
	copy(rom[0x1e000:], []byte{0x86, 0x40, 0x06, 0xcf, 0x01})
	copy(rom[0x1fffe:], []byte{0xe0, 0x00})
	l, err := newLab(rom, make([]byte, 0x8000), false, false)
	if err != nil {
		t.Fatal(err)
	}
	h := l.handler(testHost)
	call := func(body string) *httptest.ResponseRecorder {
		return request(h, "POST", "/api/command", body, testHost, "")
	}
	if w := call(`{"action":"run"}`); w.Code != 200 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	l.tick()
	s := l.snapshot()
	if !s.Stopped || s.Running || s.Fault != "" || s.CPU.PC != 0xe004 || s.Steps != 3 {
		t.Fatalf("STOP: %+v", s)
	}
	w := request(h, "GET", "/api/state", "", testHost, "")
	if !strings.Contains(w.Body.String(), `"stopped":true`) {
		t.Fatalf("state omitted STOP: %s", w.Body)
	}
	if w := call(`{"action":"tap","keys":"1"}`); w.Code != 400 {
		t.Fatalf("tap in STOP: %d %s", w.Code, w.Body)
	}
	l.tick()
	if l.snapshot().Steps != s.Steps {
		t.Fatal("clock advanced during STOP")
	}
	if w := call(`{"action":"reset"}`); w.Code != 200 || l.snapshot().Stopped || l.snapshot().Steps != 0 {
		t.Fatalf("reset after STOP: %d %s", w.Code, w.Body)
	}
}

func TestWakeFromStop(t *testing.T) {
	rom := make([]byte, 0x20000)
	copy(rom[0x1e000:], []byte{0x86, 0x40, 0x06, 0xcf})
	copy(rom[0x1fffe:], []byte{0xe0, 0x00})
	l, err := newLab(rom, make([]byte, 0x8000), false, true)
	if err != nil {
		t.Fatal(err)
	}
	h := l.handler(testHost)
	call := func(body string, want int) {
		t.Helper()
		if w := request(h, "POST", "/api/command", body, testHost, ""); w.Code != want {
			t.Fatalf("%s: status %d, want %d: %s", body, w.Code, want, w.Body)
		}
	}
	call(`{"action":"wake"}`, 400)
	call(`{"action":"handset","offHook":false}`, 200)
	l.phone.Board.Config.Data[5], l.phone.Board.Flash.Data[7] = 21, 42
	call(`{"action":"run"}`, 200)
	l.tick()
	call(`{"action":"handset","offHook":false}`, 200)
	if !l.snapshot().Stopped {
		t.Fatal("setting on-hook again woke the phone")
	}
	call(`{"action":"handset","offHook":true}`, 200)
	if s := l.snapshot(); s.Stopped || !s.Running || !s.OffHook || s.Steps != 0 || s.CPU.PC != 0xe000 {
		t.Fatalf("lift should boot and resume: %+v", s)
	}
	if l.phone.Board.Config.Data[5] != 21 || l.phone.Board.Flash.Data[7] != 42 {
		t.Fatal("wake lost NVM")
	}
	l.tick()
	call(`{"action":"handset","offHook":true}`, 200)
	if !l.snapshot().Stopped {
		t.Fatal("setting off-hook again woke the phone without a lift")
	}
	call(`{"action":"wake","resume":false}`, 200)
	if s := l.snapshot(); s.Stopped || s.Running || !s.OffHook || s.Steps != 0 {
		t.Fatalf("explicit wake should boot paused: %+v", s)
	}
}
