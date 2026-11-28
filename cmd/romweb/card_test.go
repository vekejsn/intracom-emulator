package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestCardCommands(t *testing.T) {
	l, err := newLab(make([]byte, 0x20000), make([]byte, 0x8000), false, false)
	if err != nil {
		t.Fatal(err)
	}
	h := l.handler(testHost)
	call := func(body string, code int, match string) {
		t.Helper()
		w := request(h, http.MethodPost, "/api/command", body, testHost, "")
		if w.Code != code || !strings.Contains(w.Body.String(), match) {
			t.Fatalf("status %d, body %s", w.Code, w.Body)
		}
	}
	call(`{"action":"insert_card","cardId":"bad"}`, 400, "16 hex digits")
	call(`{"action":"insert_card","cardId":"0034560100000078","credit":120}`, 200, `"card":{"id":"0034560100000078","credit":120}`)
	call(`{"action":"insert_card","cardId":"0034560100000078"}`, 400, "remove the current test card")
	call(`{"action":"remove_card"}`, 200, `"card":null`)
	call(`{"action":"insert_card","cardId":"0034560100000078"}`, 200, `"credit":100`)
	call(`{"action":"reset"}`, 200, `"card":null`)
}
