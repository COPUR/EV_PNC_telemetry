package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/copur/ev_pnc_telemetry/internal/history"
	"github.com/copur/ev_pnc_telemetry/internal/ingest"
)

func TestTelemetrydEndpoints(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	srv := NewServer(ingest.NewStore(), history.NewStore(0), func() time.Time { return now })
	h := srv.Handler()

	// Health & Ready
	for _, path := range []string{"/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned %d", path, rec.Code)
		}
	}

	// Not ready -> 503
	srv.ready.Store(false)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when not ready, got %d", rec.Code)
	}
	srv.ready.Store(true)

	// Ingest live update
	payload := `{"evse_uid":"TR*ZES*E1","source":"OCPI_PUSH","status":"OUTOFORDER","available_power_kw":0}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ingest", bytes.NewBufferString(payload)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /ingest expected 202, got %d: %s", rec.Code, rec.Body.String())
	}

	// Summary shows 1 live EVSE, 1 active outage, 1 pending outbox event
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/summary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /summary expected 200, got %d", rec.Code)
	}
	var sum map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum["live_count"] != float64(1) || sum["active_outages"] != float64(1) || sum["outbox_pending_count"] != float64(1) {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	// Advance clock by 20 minutes -> summary transitions EVSE to stale
	now = now.Add(20 * time.Minute)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/summary", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum["stale_count"] != float64(1) || sum["live_count"] != float64(0) || sum["outbox_pending_count"] != float64(2) {
		t.Fatalf("unexpected summary after staleness: %+v", sum)
	}

	// GET /evses/{uid} returns STALE / UNKNOWN
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/evses/TR*ZES*E1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /evses expected 200, got %d", rec.Code)
	}
	var st ingest.EVSEState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Freshness != ingest.FreshnessStale || st.EffectiveStatus != ingest.StatusUnknown {
		t.Fatalf("unexpected evse state: %+v", st)
	}
}
