package main

import (
	"bytes"
	"net/http"
)

// A checkpoint contains only persistent memory, not a running CPU snapshot.
type checkpoint struct {
	Version   int    `json:"version"`
	ROMSHA256 string `json:"romSha256"`
	EEPROM    []byte `json:"eeprom"`
	Flash     []byte `json:"flash,omitempty"`
}

func (l *lab) getNVM(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	b := l.phone.Board
	nvm := checkpoint{Version: 1, ROMSHA256: l.romHash, EEPROM: bytes.Clone(b.Config.Data)}
	if b.Flash != nil {
		nvm.Flash = bytes.Clone(b.Flash.Data)
	}
	l.mu.Unlock()
	w.Header().Set("Content-Disposition", `attachment; filename="intracom-nvm.json"`)
	writeJSON(w, http.StatusOK, nvm)
}

func (l *lab) putNVM(w http.ResponseWriter, r *http.Request) {
	var nvm checkpoint
	if !readJSON(w, r, 400*1024, &nvm) {
		return
	}
	if nvm.Version != 1 || nvm.ROMSHA256 != l.romHash || len(nvm.EEPROM) != 0x8000 || (nvm.Flash != nil && len(nvm.Flash) != 0x40000) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "checkpoint must use version 1, the current ROM hash, and valid EEPROM/flash sizes"})
		return
	}
	l.mu.Lock()
	if l.running {
		l.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "pause the phone before restoring a checkpoint"})
		return
	}
	err := l.reset(nvm.EEPROM, nvm.Flash, l.service)
	s := l.snapshot()
	l.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s)
}
