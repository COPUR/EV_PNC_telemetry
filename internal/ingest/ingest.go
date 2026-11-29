// Package ingest implements live EVSE status and power availability ingestion
// with the 15-minute freshness rule (CP-DATA-001) and transactional outbox
// records for ev.telemetry.evse-availability-changed.v1 (ADR-0010, ADR-0011).
package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"time"
)

// FreshnessWindow is the maximum age for a status to be considered live (CP-DATA-001).
const FreshnessWindow = 15 * time.Minute

// TopicAvailabilityChanged is the Kafka topic owned by telemetry for derived availability.
const TopicAvailabilityChanged = "ev.telemetry.evse-availability-changed.v1"

// Freshness states derived from ObservedAt against query/sweep time.
const (
	FreshnessLive    = "LIVE"
	FreshnessStale   = "STALE"
	FreshnessUnknown = "UNKNOWN"
)

// Canonical EVSE status values.
const (
	StatusAvailable   = "AVAILABLE"
	StatusCharging    = "CHARGING"
	StatusReserved    = "RESERVED"
	StatusOutOfOrder  = "OUTOFORDER"
	StatusInoperative = "INOPERATIVE"
	StatusUnknown     = "UNKNOWN"
)

// Ingestion channels.
const (
	SourceOCPIPush    = "OCPI_PUSH"
	SourceOCPIPull    = "OCPI_PULL"
	SourceHubjectOICP = "HUBJECT_OICP"
	SourceGireveOCPI  = "GIREVE_OCPI"
)

// StatusUpdate is a normalized live status & power availability update from a channel.
type StatusUpdate struct {
	EvseUID          string    `json:"evse_uid"`
	Source           string    `json:"source"`
	Status           string    `json:"status"`
	AvailablePowerKW float64   `json:"available_power_kw"`
	ObservedAt       time.Time `json:"observed_at"`
	CorrelationID    string    `json:"correlation_id,omitempty"`
	Traceparent      string    `json:"traceparent,omitempty"`
}

// EVSEState is the evaluated availability state for an EVSE at a given instant.
type EVSEState struct {
	EvseUID          string    `json:"evse_uid"`
	Source           string    `json:"source,omitempty"`
	RawStatus        string    `json:"raw_status"`
	EffectiveStatus  string    `json:"effective_status"`
	Freshness        string    `json:"freshness"`
	Live             bool      `json:"live"`
	AvailablePowerKW float64   `json:"available_power_kw"`
	ObservedAt       time.Time `json:"observed_at,omitempty"`
}

// OutboxEvent is an outbox row matching the ADR-0010 envelope and ev.telemetry.evse-availability-changed.v1 payload.
type OutboxEvent struct {
	Topic      string              `json:"topic"`
	Key        string              `json:"key"`
	Headers    map[string]string   `json:"headers"`
	Payload    AvailabilityPayload `json:"payload"`
	CreatedAt  time.Time           `json:"created_at"`
	Dispatched bool                `json:"dispatched"`
}

// AvailabilityPayload carries the derived availability with freshness flag and source.
type AvailabilityPayload struct {
	EvseUID          string    `json:"evse_uid"`
	EffectiveStatus  string    `json:"effective_status"`
	RawStatus        string    `json:"raw_status"`
	Freshness        string    `json:"freshness"`
	Live             bool      `json:"live"`
	AvailablePowerKW float64   `json:"available_power_kw"`
	Source           string    `json:"source"`
	ObservedAt       time.Time `json:"observed_at"`
}

type storedRecord struct {
	update     StatusUpdate
	staledSent bool
}

// Store holds the latest EVSE status records and pending outbox events.
type Store struct {
	mu      sync.RWMutex
	records map[string]*storedRecord
	outbox  []OutboxEvent
	seenIDs map[string]bool
	seq     uint64
}

// NewStore creates an initialized in-memory ingest store.
func NewStore() *Store {
	return &Store{
		records: make(map[string]*storedRecord),
		seenIDs: make(map[string]bool),
	}
}

// Ingest validates and stores a status update, emitting an outbox event if state changed.
// Out-of-order updates older than the current stored ObservedAt are ignored idempotently.
func (s *Store) Ingest(u StatusUpdate, now time.Time) (EVSEState, bool, error) {
	if u.EvseUID == "" {
		return EVSEState{}, false, fmt.Errorf("evse_uid is required")
	}
	if !validStatus(u.Status) {
		return EVSEState{}, false, fmt.Errorf("evse %s: invalid status %q", u.EvseUID, u.Status)
	}
	if !validSource(u.Source) {
		return EVSEState{}, false, fmt.Errorf("evse %s: invalid source %q", u.EvseUID, u.Source)
	}
	if u.AvailablePowerKW < 0 {
		return EVSEState{}, false, fmt.Errorf("evse %s: negative available_power_kw", u.EvseUID)
	}
	if u.ObservedAt.IsZero() {
		u.ObservedAt = now.UTC()
	} else {
		u.ObservedAt = u.ObservedAt.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, exists := s.records[u.EvseUID]
	if exists && u.ObservedAt.Before(cur.update.ObservedAt) {
		return evaluate(cur.update, now), false, nil
	}

	prevState := EVSEState{EffectiveStatus: StatusUnknown, Freshness: FreshnessUnknown}
	if exists {
		prevState = evaluate(cur.update, now)
	}

	nextState := evaluate(u, now)
	s.records[u.EvseUID] = &storedRecord{
		update:     u,
		staledSent: nextState.Freshness == FreshnessStale,
	}

	changed := !exists ||
		prevState.EffectiveStatus != nextState.EffectiveStatus ||
		prevState.Freshness != nextState.Freshness ||
		prevState.AvailablePowerKW != nextState.AvailablePowerKW ||
		cur.update.Source != u.Source

	if changed {
		emitted := s.appendOutboxLocked(nextState, u.CorrelationID, u.Traceparent, now.UTC())
		return nextState, emitted, nil
	}
	return nextState, false, nil
}

// Get returns the evaluated state of an EVSE at time now.
func (s *Store) Get(evseUID string, now time.Time) EVSEState {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.records[evseUID]
	if !ok {
		return EVSEState{
			EvseUID:         evseUID,
			RawStatus:       StatusUnknown,
			EffectiveStatus: StatusUnknown,
			Freshness:       FreshnessUnknown,
			Live:            false,
		}
	}
	return evaluate(rec.update, now)
}

// List returns all known EVSE states sorted by EvseUID at time now.
func (s *Store) List(now time.Time) []EVSEState {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]EVSEState, 0, len(s.records))
	for _, rec := range s.records {
		out = append(out, evaluate(rec.update, now))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EvseUID < out[j].EvseUID })
	return out
}

// SweepStale transitions any previously live EVSE whose status is >= 15 minutes old
// to STALE / UNKNOWN and emits an outbox availability-changed event once per stale transition.
func (s *Store) SweepStale(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	keys := make([]string, 0, len(s.records))
	for k := range s.records {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	count := 0
	for _, k := range keys {
		rec := s.records[k]
		st := evaluate(rec.update, now)
		if st.Freshness == FreshnessStale && !rec.staledSent {
			rec.staledSent = true
			if s.appendOutboxLocked(st, rec.update.CorrelationID, rec.update.Traceparent, now.UTC()) {
				count++
			}
		}
	}
	return count
}

// Outbox returns a copy of all outbox events.
func (s *Store) Outbox() []OutboxEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]OutboxEvent, len(s.outbox))
	copy(out, s.outbox)
	return out
}

// PendingOutbox returns outbox events not yet dispatched.
func (s *Store) PendingOutbox() []OutboxEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []OutboxEvent
	for _, ev := range s.outbox {
		if !ev.Dispatched {
			out = append(out, ev)
		}
	}
	return out
}

// MarkDispatched marks an outbox event as dispatched by ce_id.
func (s *Store) MarkDispatched(ceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.outbox {
		if s.outbox[i].Headers["ce_id"] == ceID {
			s.outbox[i].Dispatched = true
			return true
		}
	}
	return false
}

func (s *Store) appendOutboxLocked(st EVSEState, corrID, traceparent string, createdAt time.Time) bool {
	s.seq++
	ceID := deterministicEventID(st, createdAt, s.seq)
	if s.seenIDs[ceID] {
		return false
	}
	s.seenIDs[ceID] = true

	headers := map[string]string{
		"ce_id":         ceID,
		"ce_type":       TopicAvailabilityChanged,
		"ce_source":     "telemetry",
		"ce_time":       createdAt.UTC().Format(time.RFC3339Nano),
		"ce_subject":    st.EvseUID,
		"dataclass":     "public",
		"correlationid": corrID,
		"traceparent":   traceparent,
	}
	s.outbox = append(s.outbox, OutboxEvent{
		Topic:   TopicAvailabilityChanged,
		Key:     st.EvseUID,
		Headers: headers,
		Payload: AvailabilityPayload{
			EvseUID:          st.EvseUID,
			EffectiveStatus:  st.EffectiveStatus,
			RawStatus:        st.RawStatus,
			Freshness:        st.Freshness,
			Live:             st.Live,
			AvailablePowerKW: st.AvailablePowerKW,
			Source:           st.Source,
			ObservedAt:       st.ObservedAt,
		},
		CreatedAt: createdAt.UTC(),
	})
	return true
}

func evaluate(u StatusUpdate, now time.Time) EVSEState {
	age := now.UTC().Sub(u.ObservedAt.UTC())
	if age < 0 {
		age = 0
	}
	if age < FreshnessWindow {
		return EVSEState{
			EvseUID:          u.EvseUID,
			Source:           u.Source,
			RawStatus:        u.Status,
			EffectiveStatus:  u.Status,
			Freshness:        FreshnessLive,
			Live:             true,
			AvailablePowerKW: u.AvailablePowerKW,
			ObservedAt:       u.ObservedAt,
		}
	}
	return EVSEState{
		EvseUID:          u.EvseUID,
		Source:           u.Source,
		RawStatus:        u.Status,
		EffectiveStatus:  StatusUnknown,
		Freshness:        FreshnessStale,
		Live:             false,
		AvailablePowerKW: u.AvailablePowerKW,
		ObservedAt:       u.ObservedAt,
	}
}

func deterministicEventID(st EVSEState, createdAt time.Time, seq uint64) string {
	raw := fmt.Sprintf("%s|%s|%s|%s|%.3f|%s|%d",
		st.EvseUID, st.EffectiveStatus, st.Freshness, st.Source, st.AvailablePowerKW,
		createdAt.UTC().Format(time.RFC3339Nano), seq)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16])
}

func validStatus(s string) bool {
	switch s {
	case StatusAvailable, StatusCharging, StatusReserved, StatusOutOfOrder, StatusInoperative, StatusUnknown:
		return true
	}
	return false
}

func validSource(s string) bool {
	switch s {
	case SourceOCPIPush, SourceOCPIPull, SourceHubjectOICP, SourceGireveOCPI:
		return true
	}
	return false
}
