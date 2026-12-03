package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/copur/ev_pnc_telemetry/internal/corridor"
	"github.com/copur/ev_pnc_telemetry/internal/history"
	"github.com/copur/ev_pnc_telemetry/internal/ingest"
)

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "telemetryd-smoke-pipe" }

// pipeListener is an in-memory net.Listener backed by net.Pipe so the smoke test
// exercises real HTTP/1.1 client/server framing without binding host TCP ports.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{
		conns:  make(chan net.Conn),
		closed: make(chan struct{}),
	}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *pipeListener) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	serverConn, clientConn := net.Pipe()
	select {
	case l.conns <- serverConn:
		return clientConn, nil
	case <-l.closed:
		_ = serverConn.Close()
		_ = clientConn.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		_ = serverConn.Close()
		_ = clientConn.Close()
		return nil, ctx.Err()
	}
}

// TestEndToEndSmoke exercises the walking-skeleton pipeline over real HTTP/1.1:
// corridor indexing -> telemetryd health/readiness -> ingest -> EVSE state ->
// outbox -> summary -> freshness staleness transition -> graceful shutdown.
func TestEndToEndSmoke(t *testing.T) {
	rawEVSEs, err := os.ReadFile("../../testdata/evse-sample.json")
	if err != nil {
		t.Fatalf("read sample EVSEs: %v", err)
	}
	var evses []corridor.EVSE
	if err := json.Unmarshal(rawEVSEs, &evses); err != nil {
		t.Fatalf("unmarshal sample EVSEs: %v", err)
	}
	geoms, _, err := corridor.LoadGeometries("../../corridor/geometries/v0")
	if err != nil {
		t.Fatalf("load geometries: %v", err)
	}
	rules, err := corridor.LoadClusterRules("../../corridor/clusters.json")
	if err != nil {
		t.Fatalf("load cluster rules: %v", err)
	}
	idx, err := corridor.Build(evses, geoms, rules, corridor.DefaultRadiusM)
	if err != nil {
		t.Fatalf("build corridor index: %v", err)
	}
	if len(idx.Entries) == 0 {
		t.Fatal("expected at least one indexed corridor EVSE")
	}
	target := idx.Entries[0]

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	srv := NewServer(ingest.NewStore(), history.NewStore(0), clock)
	ln := newPipeListener()
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		err := httpSrv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	transport := &http.Transport{
		DialContext:       ln.DialContext,
		DisableKeepAlives: true,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   5 * time.Second,
	}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(ctx); err != nil {
			t.Errorf("http server shutdown: %v", err)
		}
		if err := <-serveErr; err != nil {
			t.Errorf("http server serve error: %v", err)
		}
	})

	baseURL := "http://telemetryd.local"

	// 1. Liveness & readiness probes.
	expectedProbeStatus := map[string]string{
		"/healthz": "ok",
		"/readyz":  "ready",
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, err := client.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		var probe struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&probe); err != nil {
			_ = resp.Body.Close()
			t.Fatalf("decode GET %s response: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || probe.Status != expectedProbeStatus[path] {
			t.Fatalf("GET %s expected 200/%q, got %d/%q", path, expectedProbeStatus[path], resp.StatusCode, probe.Status)
		}
	}

	// 2. Ingest a live AVAILABLE status for the indexed EVSE.
	ingestPayload, err := json.Marshal(ingest.StatusUpdate{
		EvseUID:          target.UID,
		Source:           ingest.SourceOCPIPush,
		Status:           ingest.StatusAvailable,
		AvailablePowerKW: target.MaxPowerKW,
		CorrelationID:    "tel-1-smoke",
	})
	if err != nil {
		t.Fatalf("marshal ingest payload: %v", err)
	}
	resp, err := client.Post(baseURL+"/ingest", "application/json", bytes.NewReader(ingestPayload))
	if err != nil {
		t.Fatalf("POST /ingest: %v", err)
	}
	var ingestResp struct {
		State         ingest.EVSEState `json:"state"`
		OutboxEmitted bool             `json:"outbox_emitted"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ingestResp); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode POST /ingest response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted || !ingestResp.OutboxEmitted ||
		ingestResp.State.EvseUID != target.UID ||
		ingestResp.State.Freshness != ingest.FreshnessLive ||
		ingestResp.State.EffectiveStatus != ingest.StatusAvailable ||
		ingestResp.State.AvailablePowerKW != target.MaxPowerKW {
		t.Fatalf("POST /ingest unexpected response: status=%d emitted=%v state=%+v", resp.StatusCode, ingestResp.OutboxEmitted, ingestResp.State)
	}

	// 3. Query GET /evses/{uid} and verify LIVE state.
	resp, err = client.Get(baseURL + "/evses/" + target.UID)
	if err != nil {
		t.Fatalf("GET /evses/%s: %v", target.UID, err)
	}
	var state ingest.EVSEState
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode GET /evses response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !state.Live ||
		state.Freshness != ingest.FreshnessLive ||
		state.EffectiveStatus != ingest.StatusAvailable ||
		state.AvailablePowerKW != target.MaxPowerKW {
		t.Fatalf("unexpected EVSE state: status=%d state=%+v", resp.StatusCode, state)
	}

	// 4. Query GET /outbox and verify availability-changed event envelope.
	resp, err = client.Get(baseURL + "/outbox")
	if err != nil {
		t.Fatalf("GET /outbox: %v", err)
	}
	var outboxResp struct {
		Events []ingest.OutboxEvent `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&outboxResp); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode GET /outbox response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(outboxResp.Events) != 1 {
		t.Fatalf("expected 1 outbox event, got status=%d len=%d", resp.StatusCode, len(outboxResp.Events))
	}
	ev := outboxResp.Events[0]
	if ev.Topic != ingest.TopicAvailabilityChanged ||
		ev.Key != target.UID ||
		ev.Headers["ce_subject"] != target.UID ||
		ev.Headers["ce_source"] != "telemetry" ||
		ev.Headers["correlationid"] != "tel-1-smoke" ||
		ev.Payload.Freshness != ingest.FreshnessLive ||
		ev.Payload.EffectiveStatus != ingest.StatusAvailable ||
		!ev.Payload.Live ||
		ev.Payload.AvailablePowerKW != target.MaxPowerKW {
		t.Fatalf("unexpected outbox event: %+v", ev)
	}

	// 5. Record an OUTOFORDER transition and verify summary tracks active outage.
	advance(1 * time.Minute)
	outagePayload, err := json.Marshal(ingest.StatusUpdate{
		EvseUID:          target.UID,
		Source:           ingest.SourceOCPIPush,
		Status:           ingest.StatusOutOfOrder,
		AvailablePowerKW: 0,
		CorrelationID:    "tel-1-smoke-outage",
	})
	if err != nil {
		t.Fatalf("marshal outage payload: %v", err)
	}
	resp, err = client.Post(baseURL+"/ingest", "application/json", bytes.NewReader(outagePayload))
	if err != nil {
		t.Fatalf("POST /ingest outage: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /ingest outage expected 202, got %d", resp.StatusCode)
	}

	resp, err = client.Get(baseURL + "/summary")
	if err != nil {
		t.Fatalf("GET /summary: %v", err)
	}
	var summary map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode GET /summary: %v", err)
	}
	_ = resp.Body.Close()
	if summary["live_count"] != float64(1) ||
		summary["active_outages"] != float64(1) ||
		summary["outbox_pending_count"] != float64(2) ||
		summary["availability_topic_name"] != ingest.TopicAvailabilityChanged {
		t.Fatalf("unexpected summary after outage: %+v", summary)
	}

	// 6. Advance past 15-minute freshness window and verify STALE / UNKNOWN transition.
	advance(20 * time.Minute)
	resp, err = client.Get(baseURL + "/summary")
	if err != nil {
		t.Fatalf("GET /summary after staleness: %v", err)
	}
	if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode stale GET /summary: %v", err)
	}
	_ = resp.Body.Close()
	if summary["stale_count"] != float64(1) || summary["live_count"] != float64(0) || summary["outbox_pending_count"] != float64(3) {
		t.Fatalf("unexpected summary after staleness: %+v", summary)
	}

	// 7. Verify GET /evses/{uid} and GET /outbox reflect the STALE / UNKNOWN transition.
	resp, err = client.Get(baseURL + "/evses/" + target.UID)
	if err != nil {
		t.Fatalf("GET /evses/%s after staleness: %v", target.UID, err)
	}
	var staleState ingest.EVSEState
	if err := json.NewDecoder(resp.Body).Decode(&staleState); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode stale GET /evses response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || staleState.Live ||
		staleState.Freshness != ingest.FreshnessStale ||
		staleState.EffectiveStatus != ingest.StatusUnknown ||
		staleState.RawStatus != ingest.StatusOutOfOrder {
		t.Fatalf("unexpected stale EVSE state: status=%d state=%+v", resp.StatusCode, staleState)
	}

	resp, err = client.Get(baseURL + "/outbox")
	if err != nil {
		t.Fatalf("GET /outbox after staleness: %v", err)
	}
	var staleOutbox struct {
		Events []ingest.OutboxEvent `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&staleOutbox); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode stale GET /outbox response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(staleOutbox.Events) != 3 {
		t.Fatalf("expected 3 outbox events after staleness, got status=%d len=%d", resp.StatusCode, len(staleOutbox.Events))
	}
	staleEv := staleOutbox.Events[2]
	if staleEv.Topic != ingest.TopicAvailabilityChanged ||
		staleEv.Key != target.UID ||
		staleEv.Payload.Freshness != ingest.FreshnessStale ||
		staleEv.Payload.EffectiveStatus != ingest.StatusUnknown ||
		staleEv.Payload.Live {
		t.Fatalf("unexpected stale outbox event: %+v", staleEv)
	}
}
