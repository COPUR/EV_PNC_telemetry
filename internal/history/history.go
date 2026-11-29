// Package history maintains append-only EVSE status/fault history, outage durations
// (CP-DATA-002), simultaneous session power-sharing samples (CP-IDLE-004), and
// historical occupancy and arrival profiles by weekday, hour, and peak/normal (CP-DATA-003).
package history

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// DefaultRetention keeps at least two seasons of telemetry history (CP-DATA-002).
const DefaultRetention = 365 * 24 * time.Hour

// StatusChange is an immutable append-only status or fault event.
type StatusChange struct {
	EvseUID    string    `json:"evse_uid"`
	Status     string    `json:"status"`
	Source     string    `json:"source"`
	OccurredAt time.Time `json:"occurred_at"`
	Detail     string    `json:"detail,omitempty"`
}

// Outage represents a fault interval from OUTOFORDER/INOPERATIVE until recovery.
type Outage struct {
	EvseUID     string        `json:"evse_uid"`
	FaultStatus string        `json:"fault_status"`
	Source      string        `json:"source"`
	StartedAt   time.Time     `json:"started_at"`
	RecoveredAt *time.Time    `json:"recovered_at,omitempty"`
	Duration    time.Duration `json:"duration"`
	Open        bool          `json:"open"`
}

// SessionPower captures one active session's delivered power at a site group (CP-IDLE-004).
type SessionPower struct {
	SessionID   string  `json:"session_id"`
	EvseUID     string  `json:"evse_uid"`
	DeliveredKW float64 `json:"delivered_kw"`
}

// SimultaneousGroupSample records concurrent sessions at an EVSE group.
type SimultaneousGroupSample struct {
	GroupID        string         `json:"group_id"`
	ObservedAt     time.Time      `json:"observed_at"`
	SessionCount   int            `json:"session_count"`
	TotalPowerKW   float64        `json:"total_power_kw"`
	AveragePowerKW float64        `json:"average_power_kw"`
	Sessions       []SessionPower `json:"sessions"`
}

// OccupancySample records occupancy and arrival wait at a site group for profile building.
type OccupancySample struct {
	GroupID     string        `json:"group_id"`
	ObservedAt  time.Time     `json:"observed_at"`
	Occupied    int           `json:"occupied"`
	Capacity    int           `json:"capacity"`
	Peak        bool          `json:"peak"`
	ArrivalWait time.Duration `json:"arrival_wait,omitempty"`
}

// ProfileKey identifies a historical profile bucket (CP-DATA-003).
type ProfileKey struct {
	Weekday time.Weekday `json:"weekday"`
	Hour    int          `json:"hour"`
	Peak    bool         `json:"peak"`
}

// ArrivalProfile summarizes historical occupancy and arrival waiting time in a bucket.
type ArrivalProfile struct {
	GroupID           string        `json:"group_id"`
	Key               ProfileKey    `json:"key"`
	Samples           int           `json:"samples"`
	AvgOccupancyRatio float64       `json:"avg_occupancy_ratio"`
	AvgArrivalWait    time.Duration `json:"avg_arrival_wait"`
}

// Store holds append-only history, outages, power-sharing samples, and occupancy samples.
type Store struct {
	mu           sync.RWMutex
	retention    time.Duration
	changes      map[string][]StatusChange
	openOutages  map[string]*Outage
	closedOutage []Outage
	groupPower   map[string][]SimultaneousGroupSample
	occupancy    map[string][]OccupancySample
}

// NewStore creates a history store with the given retention (defaults to DefaultRetention if <= 0).
func NewStore(retention time.Duration) *Store {
	if retention <= 0 {
		retention = DefaultRetention
	}
	return &Store{
		retention:   retention,
		changes:     make(map[string][]StatusChange),
		openOutages: make(map[string]*Outage),
		groupPower:  make(map[string][]SimultaneousGroupSample),
		occupancy:   make(map[string][]OccupancySample),
	}
}

// RecordStatusChange appends a status transition and maintains fault outage intervals.
func (s *Store) RecordStatusChange(evseUID, status, source string, at time.Time, detail string) error {
	if evseUID == "" || status == "" || source == "" || at.IsZero() {
		return fmt.Errorf("evse_uid, status, source, and occurred_at are required")
	}
	at = at.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.changes[evseUID] = append(s.changes[evseUID], StatusChange{
		EvseUID:    evseUID,
		Status:     status,
		Source:     source,
		OccurredAt: at,
		Detail:     detail,
	})

	if isFaultStatus(status) {
		if _, open := s.openOutages[evseUID]; !open {
			s.openOutages[evseUID] = &Outage{
				EvseUID:     evseUID,
				FaultStatus: status,
				Source:      source,
				StartedAt:   at,
				Open:        true,
			}
		}
		return nil
	}

	if open, exists := s.openOutages[evseUID]; exists {
		recAt := at
		dur := recAt.Sub(open.StartedAt)
		if dur < 0 {
			dur = 0
		}
		closed := *open
		closed.RecoveredAt = &recAt
		closed.Duration = dur
		closed.Open = false
		s.closedOutage = append(s.closedOutage, closed)
		delete(s.openOutages, evseUID)
	}
	return nil
}

// History returns a copy of all status changes recorded for evseUID.
func (s *Store) History(evseUID string) []StatusChange {
	s.mu.RLock()
	defer s.mu.RUnlock()

	src := s.changes[evseUID]
	out := make([]StatusChange, len(src))
	copy(out, src)
	return out
}

// Outages returns closed and open outages for evseUID (or all EVSEs if evseUID == "").
// For open outages, Duration is computed relative to now.
func (s *Store) Outages(evseUID string, now time.Time) []Outage {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now = now.UTC()
	var out []Outage
	for _, o := range s.closedOutage {
		if evseUID == "" || o.EvseUID == evseUID {
			out = append(out, o)
		}
	}
	for uid, o := range s.openOutages {
		if evseUID == "" || uid == evseUID {
			cp := *o
			if !now.Before(cp.StartedAt) {
				cp.Duration = now.Sub(cp.StartedAt)
			}
			out = append(out, cp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].EvseUID < out[j].EvseUID
		}
		return out[i].StartedAt.Before(out[j].StartedAt)
	})
	return out
}

// ActiveOutageCount returns the number of currently open faults.
func (s *Store) ActiveOutageCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.openOutages)
}

// RecordSimultaneousSessions records concurrent charging sessions at an EVSE group (CP-IDLE-004).
func (s *Store) RecordSimultaneousSessions(groupID string, at time.Time, sessions []SessionPower) (SimultaneousGroupSample, error) {
	if groupID == "" || at.IsZero() {
		return SimultaneousGroupSample{}, fmt.Errorf("group_id and observed_at are required")
	}
	var total float64
	cp := make([]SessionPower, len(sessions))
	for i, sess := range sessions {
		if sess.DeliveredKW < 0 {
			return SimultaneousGroupSample{}, fmt.Errorf("negative delivered_kw for session %s", sess.SessionID)
		}
		total += sess.DeliveredKW
		cp[i] = sess
	}
	avg := 0.0
	if len(sessions) > 0 {
		avg = total / float64(len(sessions))
	}
	sample := SimultaneousGroupSample{
		GroupID:        groupID,
		ObservedAt:     at.UTC(),
		SessionCount:   len(sessions),
		TotalPowerKW:   total,
		AveragePowerKW: avg,
		Sessions:       cp,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.groupPower[groupID] = append(s.groupPower[groupID], sample)
	return sample, nil
}

// GroupPowerSamples returns recorded simultaneous-session samples for groupID.
func (s *Store) GroupPowerSamples(groupID string) []SimultaneousGroupSample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := s.groupPower[groupID]
	out := make([]SimultaneousGroupSample, len(src))
	copy(out, src)
	return out
}

// RecordOccupancy adds an occupancy and arrival-wait observation (CP-DATA-003).
func (s *Store) RecordOccupancy(sample OccupancySample) error {
	if sample.GroupID == "" || sample.ObservedAt.IsZero() || sample.Capacity <= 0 || sample.Occupied < 0 {
		return fmt.Errorf("invalid occupancy sample")
	}
	sample.ObservedAt = sample.ObservedAt.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.occupancy[sample.GroupID] = append(s.occupancy[sample.GroupID], sample)
	return nil
}

// BuildArrivalProfiles aggregates historical occupancy & arrival wait by weekday, hour, and peak/normal.
// Hours are evaluated in UTC+3 (Europe/Istanbul) when location is nil, or the provided location.
func (s *Store) BuildArrivalProfiles(groupID string, loc *time.Location) []ArrivalProfile {
	if loc == nil {
		loc = time.FixedZone("Europe/Istanbul", 3*3600)
	}
	s.mu.RLock()
	samples := append([]OccupancySample(nil), s.occupancy[groupID]...)
	s.mu.RUnlock()

	type accum struct {
		count    int
		ratioSum float64
		waitSum  time.Duration
	}
	buckets := make(map[ProfileKey]*accum)
	for _, smp := range samples {
		local := smp.ObservedAt.In(loc)
		k := ProfileKey{Weekday: local.Weekday(), Hour: local.Hour(), Peak: smp.Peak}
		b, ok := buckets[k]
		if !ok {
			b = &accum{}
			buckets[k] = b
		}
		ratio := float64(smp.Occupied) / float64(smp.Capacity)
		if ratio > 1.0 {
			ratio = 1.0
		}
		b.count++
		b.ratioSum += ratio
		b.waitSum += smp.ArrivalWait
	}

	out := make([]ArrivalProfile, 0, len(buckets))
	for k, b := range buckets {
		out = append(out, ArrivalProfile{
			GroupID:           groupID,
			Key:               k,
			Samples:           b.count,
			AvgOccupancyRatio: b.ratioSum / float64(b.count),
			AvgArrivalWait:    b.waitSum / time.Duration(b.count),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key.Weekday != out[j].Key.Weekday {
			return out[i].Key.Weekday < out[j].Key.Weekday
		}
		if out[i].Key.Hour != out[j].Key.Hour {
			return out[i].Key.Hour < out[j].Key.Hour
		}
		return !out[i].Key.Peak && out[j].Key.Peak
	})
	return out
}

// PruneBefore removes records older than now - retention and returns removed status change count.
func (s *Store) PruneBefore(now time.Time) int {
	cutoff := now.UTC().Add(-s.retention)
	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	for uid, list := range s.changes {
		kept := list[:0]
		for _, item := range list {
			if !item.OccurredAt.Before(cutoff) {
				kept = append(kept, item)
			} else {
				removed++
			}
		}
		if len(kept) == 0 {
			delete(s.changes, uid)
		} else {
			s.changes[uid] = kept
		}
	}
	return removed
}

func isFaultStatus(status string) bool {
	return status == "OUTOFORDER" || status == "INOPERATIVE"
}
