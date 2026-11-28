package main

import (
	"embed"
	"encoding/json"
	"io"
	"mime"
	"net/http"
)

//go:embed web/index.html web/app.js web/style.css web/openapi.json
var assets embed.FS

func (l *lab) handler(host string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", asset("index.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /app.js", asset("app.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /style.css", asset("style.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /openapi.json", asset("openapi.json", "application/json"))
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		s := l.snapshot()
		l.mu.Unlock()
		writeJSON(w, http.StatusOK, s)
	})
	mux.HandleFunc("POST /api/command", l.handleCommand)
	mux.HandleFunc("GET /api/nvm", l.getNVM)
	mux.HandleFunc("PUT /api/nvm", l.putNVM)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		if origin := r.Header.Get("Origin"); r.Host != host || (origin != "" && origin != "http://"+host) {
			http.Error(w, "use http://"+host, http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func asset(name, contentType string) http.HandlerFunc {
	data, err := assets.ReadFile("web/" + name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Write(data)
	}
}

func (l *lab) handleCommand(w http.ResponseWriter, r *http.Request) {
	var c command
	if !readJSON(w, r, 1024, &c) {
		return
	}
	l.mu.Lock()
	err := l.apply(c)
	s := l.snapshot()
	l.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func readJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "expected application/json"})
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil || d.Decode(new(any)) != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid command JSON"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
