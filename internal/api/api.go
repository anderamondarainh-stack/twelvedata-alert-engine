// Package api exposes rules, alerts, live events (SSE), metrics and ingest over HTTP.
package api

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"time"

	"tdalert/internal/engine"
	"tdalert/internal/metrics"
	"tdalert/internal/model"
	"tdalert/internal/notify"
)

//go:embed web
var webFS embed.FS

// Server wires the HTTP routes.
type Server struct {
	Eng    *engine.Engine
	Disp   *notify.Dispatcher
	Broker *notify.Broker
	M      *metrics.Metrics
	Ingest http.Handler
	// Token, if set, is required as "Bearer <token>" on rule mutations.
	Token string
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.Token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		h(w, r)
	}
}

// Handler returns the route mux (Go 1.22 method patterns).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /rules", s.listRules)
	mux.HandleFunc("POST /rules", s.auth(s.createRule))
	mux.HandleFunc("DELETE /rules/{id}", s.auth(s.deleteRule))
	mux.HandleFunc("GET /alerts", s.listAlerts)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /metrics", s.metrics)
	if s.Ingest != nil {
		mux.Handle("POST /ingest", s.Ingest)
	}
	sub, err := fs.Sub(webFS, "web")
	if err == nil {
		mux.Handle("GET /", http.FileServer(http.FS(sub)))
	}
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) listRules(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Eng.Rules())
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request) {
	var in model.Rule
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := s.Eng.AddRule(in)
	switch {
	case errors.Is(err, engine.ErrDuplicate):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusCreated, out)
	}
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request) {
	if !s.Eng.RemoveRule(r.PathValue("id")) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 {
		n = 100
	}
	writeJSON(w, http.StatusOK, s.Disp.Recent(n))
}

func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) {
	snap := s.M.Snapshot()
	snap["queue_depth"] = s.Eng.QueueDepth()
	snap["rules"] = len(s.Eng.Rules())
	writeJSON(w, http.StatusOK, snap)
}

// events streams alerts as Server-Sent Events.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, cancel := s.Broker.Subscribe()
	defer cancel()
	fmt.Fprint(w, ": connected\n\n")
	fl.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case a := <-ch:
			b, err := json.Marshal(a)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: alert\nid: %s\ndata: %s\n\n", a.ID, b)
			fl.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}
