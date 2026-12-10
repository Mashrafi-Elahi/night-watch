// Package api is the HTTP layer: /health and /decide.
package api

import (
	"io"
	"net/http"

	"github.com/Mashrafi-Elahi/night-watch/internal/engine"
	"github.com/Mashrafi-Elahi/night-watch/internal/model"
	"github.com/Mashrafi-Elahi/night-watch/internal/validate"
)

// NewHandler returns the HTTP handler with a fresh engine.
func NewHandler() http.Handler { return NewHandlerWith(engine.New()) }

// NewHandlerWith serves the given engine.
func NewHandlerWith(eng *engine.Engine) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		write(w, model.Result{Status: 200, Body: []byte(`{"status":"ok"}`)})
	})
	mux.HandleFunc("/decide", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			write(w, model.Err(405, "METHOD_NOT_ALLOWED"))
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			write(w, model.Err(400, validate.Malformed))
			return
		}
		ev, code := validate.Parse(body)
		if code != "" {
			write(w, model.Err(400, code))
			return
		}
		write(w, eng.Submit(ev))
	})
	return mux
}

func write(w http.ResponseWriter, r model.Result) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(r.Status)
	_, _ = w.Write(r.Body)
}
