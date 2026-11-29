package epdk

import (
	"testing"

	"github.com/copur/ev_pnc_telemetry/internal/corridor"
)

func ptr(v float64) *float64 { return &v }

func TestReconcileDiscrepancies(t *testing.T) {
	ours := []corridor.EVSE{
		{
			UID:        "TR*ZES*MILAS1",
			LocationID: "EPDK-101",
			Operator:   "ZES",
			Name:       "Milas Pomelon",
			Lat:        ptr(37.3161),
			Lon:        ptr(27.7833),
			MaxPowerKW: 180,
			PowerType:  "DC",
			Source:     corridor.SourceOCPIFeed,
		},
		{
			UID:        "TR*TRG*BODRUM2",
			Operator:   "Trugo",
			Name:       "Bodrum Avenue",
			Lat:        ptr(37.0344),
			Lon:        ptr(27.4305),
			MaxPowerKW: 180,
			PowerType:  "DC",
			Source:     corridor.SourceOCPIFeed,
		},
		{
			UID:        "TR*USR*LOCAL",
			Operator:   "Local",
			Name:       "Unverified",
			Lat:        ptr(37.5000),
			Lon:        ptr(27.5000),
			MaxPowerKW: 22,
			PowerType:  "AC",
			Source:     corridor.SourceUserListed,
		},
	}

	epdkList := []Station{
		// Matches Milas by LocationID, but EPDK lists 120 kW (data-foundation.feature CP-DATA-004) and AC
		{
			StationID:  "EPDK-101",
			Operator:   "ZES",
			Name:       "Milas Pomelon",
			Lat:        37.3161,
			Lon:        27.7833,
			MaxPowerKW: 120,
			PowerType:  "AC",
		},
		// Matches Bodrum by operator + proximity, but coordinate drift ~300m
		{
			StationID:  "EPDK-202",
			Operator:   "Trugo",
			Name:       "Bodrum Avenue",
			Lat:        37.0370,
			Lon:        27.4305,
			MaxPowerKW: 180,
			PowerType:  "DC",
		},
		// Missing in our corridor list
		{
			StationID:  "EPDK-303",
			Operator:   "Eşarj",
			Name:       "Söke Novada",
			Lat:        37.7500,
			Lon:        27.4100,
			MaxPowerKW: 180,
			PowerType:  "DC",
		},
	}

	rep := Reconcile(ours, epdkList, Options{MatchProximityM: 500})
	if rep.Matched != 2 {
		t.Fatalf("expected 2 matched stations, got %d", rep.Matched)
	}

	counts := map[DiscrepancyKind]int{}
	for _, d := range rep.Discrepancies {
		counts[d.Kind]++
	}
	if counts[WrongPower] != 1 || counts[WrongConnector] != 1 || counts[WrongCoordinates] != 1 ||
		counts[MissingInCorridor] != 1 || counts[MissingInEPDK] != 1 {
		t.Fatalf("unexpected discrepancy counts: %+v (%+v)", counts, rep.Discrepancies)
	}
}
