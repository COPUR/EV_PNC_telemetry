package ingest

import (
	"sync"
	"testing"
	"time"
)

func TestFreshnessRule15Minutes(t *testing.T) {
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	st := NewStore()

	// Never observed -> UNKNOWN
	unknown := st.Get("TR*ZES*E1", base)
	if unknown.Freshness != FreshnessUnknown || unknown.EffectiveStatus != StatusUnknown || unknown.Live {
		t.Fatalf("unexpected initial state: %+v", unknown)
	}

	// Observed 14m59s ago -> LIVE
	got, emitted, err := st.Ingest(StatusUpdate{
		EvseUID:          "TR*ZES*E1",
		Source:           SourceOCPIPush,
		Status:           StatusAvailable,
		AvailablePowerKW: 180,
		ObservedAt:       base.Add(-14*time.Minute - 59*time.Second),
		CorrelationID:    "corr-1",
	}, base)
	if err != nil {
		t.Fatalf("ingest failed: %v", err)
	}
	if !emitted {
		t.Fatalf("expected initial ingest to emit outbox event")
	}
	if !got.Live || got.Freshness != FreshnessLive || got.EffectiveStatus != StatusAvailable {
		t.Fatalf("expected LIVE AVAILABLE at 14m59s, got %+v", got)
	}

	// At +1s (exactly 15m00s old) -> STALE and EffectiveStatus UNKNOWN
	staleAt := base.Add(1 * time.Second)
	got15 := st.Get("TR*ZES*E1", staleAt)
	if got15.Live || got15.Freshness != FreshnessStale || got15.EffectiveStatus != StatusUnknown {
		t.Fatalf("expected STALE UNKNOWN at 15m00s, got %+v", got15)
	}

	// SweepStale emits exactly one outbox event for transition to STALE
	swept := st.SweepStale(staleAt)
	if swept != 1 {
		t.Fatalf("expected 1 swept event, got %d", swept)
	}
	if again := st.SweepStale(staleAt.Add(time.Minute)); again != 0 {
		t.Fatalf("expected idempotent second sweep=0, got %d", again)
	}

	events := st.Outbox()
	if len(events) != 2 {
		t.Fatalf("expected 2 outbox events, got %d", len(events))
	}
	ev := events[1]
	if ev.Topic != TopicAvailabilityChanged || ev.Key != "TR*ZES*E1" {
		t.Fatalf("unexpected outbox topic/key: %+v", ev)
	}
	if ev.Headers["ce_type"] != TopicAvailabilityChanged || ev.Headers["ce_subject"] != "TR*ZES*E1" || ev.Headers["dataclass"] != "public" {
		t.Fatalf("missing required ADR-0010 headers: %+v", ev.Headers)
	}
	if ev.Payload.Freshness != FreshnessStale || ev.Payload.EffectiveStatus != StatusUnknown {
		t.Fatalf("expected STALE/UNKNOWN payload, got %+v", ev.Payload)
	}
}

func TestOutOfOrderAndDispatch(t *testing.T) {
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	st := NewStore()

	if _, _, err := st.Ingest(StatusUpdate{
		EvseUID: "E1", Source: SourceHubjectOICP, Status: StatusCharging, AvailablePowerKW: 120, ObservedAt: base,
	}, base); err != nil {
		t.Fatal(err)
	}

	// Older timestamp ignored
	cur, emitted, err := st.Ingest(StatusUpdate{
		EvseUID: "E1", Source: SourceHubjectOICP, Status: StatusAvailable, AvailablePowerKW: 180, ObservedAt: base.Add(-time.Minute),
	}, base)
	if err != nil {
		t.Fatal(err)
	}
	if emitted || cur.EffectiveStatus != StatusCharging {
		t.Fatalf("older update should be ignored, got emitted=%v cur=%+v", emitted, cur)
	}

	pending := st.PendingOutbox()
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending event, got %d", len(pending))
	}
	if !st.MarkDispatched(pending[0].Headers["ce_id"]) {
		t.Fatalf("MarkDispatched failed")
	}
	if len(st.PendingOutbox()) != 0 {
		t.Fatalf("expected 0 pending after dispatch")
	}
}

func TestValidationAndConcurrency(t *testing.T) {
	st := NewStore()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	if _, _, err := st.Ingest(StatusUpdate{Source: SourceOCPIPush, Status: StatusAvailable}, now); err == nil {
		t.Fatalf("expected error for missing evse_uid")
	}
	if _, _, err := st.Ingest(StatusUpdate{EvseUID: "E1", Source: "BAD", Status: StatusAvailable}, now); err == nil {
		t.Fatalf("expected error for invalid source")
	}
	if _, _, err := st.Ingest(StatusUpdate{EvseUID: "E1", Source: SourceOCPIPush, Status: "BOGUS"}, now); err == nil {
		t.Fatalf("expected error for invalid status")
	}
	if _, _, err := st.Ingest(StatusUpdate{EvseUID: "E1", Source: SourceOCPIPush, Status: StatusAvailable, AvailablePowerKW: -5}, now); err == nil {
		t.Fatalf("expected error for negative power")
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			uid := "EVSE-1"
			if idx%2 == 0 {
				uid = "EVSE-2"
			}
			_, _, _ = st.Ingest(StatusUpdate{
				EvseUID:          uid,
				Source:           SourceGireveOCPI,
				Status:           StatusAvailable,
				AvailablePowerKW: float64(150 + idx),
				ObservedAt:       now.Add(time.Duration(idx) * time.Second),
			}, now.Add(time.Duration(idx)*time.Second))
			_ = st.Get(uid, now.Add(time.Duration(idx)*time.Second))
			_ = st.List(now.Add(20 * time.Minute))
		}(i)
	}
	wg.Wait()
	if got := len(st.List(now)); got != 2 {
		t.Fatalf("expected 2 EVSEs, got %d", got)
	}
}
