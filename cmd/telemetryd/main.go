// Command telemetryd runs the EV_PNC_telemetry HTTP service exposing health,
// readiness, summary, live status ingest, and outbox inspection endpoints.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/copur/ev_pnc_telemetry/internal/history"
	"github.com/copur/ev_pnc_telemetry/internal/ingest"
)

// Server wires ingest and history stores to stdlib HTTP handlers.
type Server struct {
	ingest  *ingest.Store
	history *history.Store
	now     func() time.Time
	ready   atomic.Bool
}

// NewServer creates a Server with an initialized ingest and history store.
func NewServer(ing *ingest.Store, hist *history.Store, clock func() time.Time) *Server {
	if ing == nil {
		ing = ingest.NewStore()
	}
	if hist == nil {
		hist = history.NewStore(0)
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	s := &Server{ingest: ing, history: hist, now: clock}
	s.ready.Store(true)
	return s
}

// Handler returns the HTTP handler with all telemetryd routes registered.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /summary", s.handleSummary)
	mux.HandleFunc("POST /ingest", s.handleIngest)
	mux.HandleFunc("GET /evses/{uid}", s.handleGetEVSE)
	mux.HandleFunc("GET /outbox", s.handleOutbox)
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	if !s.ready.Load() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) handleSummary(w http.ResponseWriter, _ *http.Request) {
	now := s.now().UTC()
	s.ingest.SweepStale(now)
	states := s.ingest.List(now)
	var liveCount, staleCount, unknownCount int
	for _, st := range states {
		switch st.Freshness {
		case ingest.FreshnessLive:
			liveCount++
		case ingest.FreshnessStale:
			staleCount++
		default:
			unknownCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"as_of":                   now.Format(time.RFC3339),
		"freshness_window_sec":    int(ingest.FreshnessWindow.Seconds()),
		"evse_total":              len(states),
		"live_count":              liveCount,
		"stale_count":             staleCount,
		"unknown_count":           unknownCount,
		"active_outages":          s.history.ActiveOutageCount(),
		"outbox_pending_count":    len(s.ingest.PendingOutbox()),
		"outbox_total_count":      len(s.ingest.Outbox()),
		"availability_topic_name": ingest.TopicAvailabilityChanged,
	})
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read body"})
		return
	}
	var upd ingest.StatusUpdate
	if err := json.Unmarshal(body, &upd); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json payload"})
		return
	}
	now := s.now().UTC()
	state, emitted, err := s.ingest.Ingest(upd, now)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.history.RecordStatusChange(state.EvseUID, state.RawStatus, state.Source, state.ObservedAt, "ingest")
	writeJSON(w, http.StatusAccepted, map[string]any{
		"state":          state,
		"outbox_emitted": emitted,
	})
}

func (s *Server) handleGetEVSE(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "uid required"})
		return
	}
	st := s.ingest.Get(uid, s.now().UTC())
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleOutbox(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"events": s.ingest.PendingOutbox(),
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func serve(ctx context.Context, ln net.Listener, srv *Server) error {
	if srv == nil {
		srv = NewServer(nil, nil, nil)
	}
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		srv.ready.Store(false)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return <-errCh
	}
}

func run(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serve(ctx, ln, NewServer(nil, nil, nil))
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *addr); err != nil {
		fmt.Fprintln(os.Stderr, "telemetryd:", err)
		os.Exit(1)
	}
}
