// Package epdk implements weekly reconciliation between our corridor EVSE list
// and the EPDK charging-station list / Şarj@TR dataset (CP-DATA-004).
package epdk

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/copur/ev_pnc_telemetry/internal/corridor"
	"github.com/copur/ev_pnc_telemetry/internal/geo"
)

// Default thresholds for discrepancy detection.
const (
	DefaultMaxCoordinateDriftM = 100.0
	DefaultMaxPowerDiffKW      = 0.5
)

// DiscrepancyKind classifies a reconciliation mismatch (CP-DATA-004).
type DiscrepancyKind string

const (
	MissingInCorridor DiscrepancyKind = "missing_in_corridor"
	MissingInEPDK     DiscrepancyKind = "missing_in_epdk"
	WrongCoordinates  DiscrepancyKind = "wrong_coordinates"
	WrongPower        DiscrepancyKind = "wrong_power"
	WrongConnector    DiscrepancyKind = "wrong_connector"
)

// Station is a record from the EPDK charging-station list / Şarj@TR.
type Station struct {
	StationID  string  `json:"station_id"`
	EvseUID    string  `json:"evse_uid,omitempty"`
	Name       string  `json:"name"`
	Operator   string  `json:"operator"`
	Lat        float64 `json:"lat"`
	Lon        float64 `json:"lon"`
	MaxPowerKW float64 `json:"max_power_kw"`
	PowerType  string  `json:"power_type"` // AC or DC
}

// Discrepancy is a single actionable reconciliation difference.
type Discrepancy struct {
	Kind      DiscrepancyKind `json:"kind"`
	StationID string          `json:"station_id,omitempty"`
	EvseUID   string          `json:"evse_uid,omitempty"`
	Operator  string          `json:"operator,omitempty"`
	Name      string          `json:"name,omitempty"`
	Detail    string          `json:"detail"`
}

// Report summarizes a reconciliation run.
type Report struct {
	CorridorCount int           `json:"corridor_count"`
	EPDKCount     int           `json:"epdk_count"`
	Matched       int           `json:"matched"`
	Discrepancies []Discrepancy `json:"discrepancies"`
}

// Options tunes reconciliation tolerances.
type Options struct {
	MaxCoordinateDriftM float64
	MaxPowerDiffKW      float64
	MatchProximityM     float64
}

// Reconcile compares our corridor EVSE list against the EPDK station list.
// Matches primarily by EvseUID/StationID, falling back to same operator + proximity <= MatchProximityM.
func Reconcile(ours []corridor.EVSE, epdkStations []Station, opts Options) Report {
	if opts.MaxCoordinateDriftM <= 0 {
		opts.MaxCoordinateDriftM = DefaultMaxCoordinateDriftM
	}
	if opts.MaxPowerDiffKW <= 0 {
		opts.MaxPowerDiffKW = DefaultMaxPowerDiffKW
	}
	if opts.MatchProximityM <= 0 {
		opts.MatchProximityM = 250.0
	}

	rep := Report{
		CorridorCount: len(ours),
		EPDKCount:     len(epdkStations),
		Discrepancies: []Discrepancy{},
	}

	usedOurs := make([]bool, len(ours))
	for _, st := range epdkStations {
		idx := findMatch(st, ours, usedOurs, opts.MatchProximityM)
		if idx < 0 {
			rep.Discrepancies = append(rep.Discrepancies, Discrepancy{
				Kind:      MissingInCorridor,
				StationID: st.StationID,
				EvseUID:   st.EvseUID,
				Operator:  st.Operator,
				Name:      st.Name,
				Detail:    "station present in EPDK list but missing in corridor EVSE list",
			})
			continue
		}
		usedOurs[idx] = true
		rep.Matched++
		ev := ours[idx]

		if ev.Lat != nil && ev.Lon != nil {
			dist := geo.DistanceM(geo.Point{Lat: *ev.Lat, Lon: *ev.Lon}, geo.Point{Lat: st.Lat, Lon: st.Lon})
			if dist > opts.MaxCoordinateDriftM {
				rep.Discrepancies = append(rep.Discrepancies, Discrepancy{
					Kind:      WrongCoordinates,
					StationID: st.StationID,
					EvseUID:   ev.UID,
					Operator:  ev.Operator,
					Name:      ev.Name,
					Detail:    fmt.Sprintf("coordinate drift %.1fm exceeds %.1fm", dist, opts.MaxCoordinateDriftM),
				})
			}
		} else {
			rep.Discrepancies = append(rep.Discrepancies, Discrepancy{
				Kind:      WrongCoordinates,
				StationID: st.StationID,
				EvseUID:   ev.UID,
				Operator:  ev.Operator,
				Name:      ev.Name,
				Detail:    "corridor EVSE has no coordinates while EPDK provides them",
			})
		}

		if math.Abs(ev.MaxPowerKW-st.MaxPowerKW) > opts.MaxPowerDiffKW {
			rep.Discrepancies = append(rep.Discrepancies, Discrepancy{
				Kind:      WrongPower,
				StationID: st.StationID,
				EvseUID:   ev.UID,
				Operator:  ev.Operator,
				Name:      ev.Name,
				Detail:    fmt.Sprintf("wrong power: corridor=%.1fkW epdk=%.1fkW", ev.MaxPowerKW, st.MaxPowerKW),
			})
		}

		if st.PowerType != "" && ev.PowerType != "" && !strings.EqualFold(ev.PowerType, st.PowerType) {
			rep.Discrepancies = append(rep.Discrepancies, Discrepancy{
				Kind:      WrongConnector,
				StationID: st.StationID,
				EvseUID:   ev.UID,
				Operator:  ev.Operator,
				Name:      ev.Name,
				Detail:    fmt.Sprintf("wrong connector type: corridor=%s epdk=%s", ev.PowerType, st.PowerType),
			})
		}
	}

	for i, ev := range ours {
		if usedOurs[i] {
			continue
		}
		rep.Discrepancies = append(rep.Discrepancies, Discrepancy{
			Kind:     MissingInEPDK,
			EvseUID:  ev.UID,
			Operator: ev.Operator,
			Name:     ev.Name,
			Detail:   "corridor EVSE not matched in EPDK station list",
		})
	}

	sort.Slice(rep.Discrepancies, func(i, j int) bool {
		a, b := rep.Discrepancies[i], rep.Discrepancies[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.EvseUID != b.EvseUID {
			return a.EvseUID < b.EvseUID
		}
		return a.StationID < b.StationID
	})
	return rep
}

func findMatch(st Station, ours []corridor.EVSE, used []bool, maxProxM float64) int {
	for i, ev := range ours {
		if used[i] {
			continue
		}
		if st.EvseUID != "" && strings.EqualFold(ev.UID, st.EvseUID) {
			return i
		}
		if st.StationID != "" && (strings.EqualFold(ev.LocationID, st.StationID) || strings.EqualFold(ev.SiteID, st.StationID) || strings.EqualFold(ev.UID, st.StationID)) {
			return i
		}
	}
	bestIdx := -1
	bestDist := maxProxM
	for i, ev := range ours {
		if used[i] || ev.Lat == nil || ev.Lon == nil {
			continue
		}
		if st.Operator != "" && ev.Operator != "" && !strings.EqualFold(st.Operator, ev.Operator) {
			continue
		}
		d := geo.DistanceM(geo.Point{Lat: *ev.Lat, Lon: *ev.Lon}, geo.Point{Lat: st.Lat, Lon: st.Lon})
		if d <= bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	return bestIdx
}
