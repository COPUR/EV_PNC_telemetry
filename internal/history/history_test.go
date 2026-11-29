package history

import (
	"testing"
	"time"
)

func TestOutageHistoryAndDuration(t *testing.T) {
	st := NewStore(0)
	t0 := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)

	if err := st.RecordStatusChange("TR*ZES*E1", "OUTOFORDER", "OCPI_PUSH", t0, "connector fault"); err != nil {
		t.Fatal(err)
	}
	if st.ActiveOutageCount() != 1 {
		t.Fatalf("expected 1 active outage")
	}

	// 3 hours later, recovers to AVAILABLE (data-foundation.feature CP-DATA-002)
	t1 := t0.Add(3 * time.Hour)
	if err := st.RecordStatusChange("TR*ZES*E1", "AVAILABLE", "OCPI_PUSH", t1, "recovered"); err != nil {
		t.Fatal(err)
	}
	if st.ActiveOutageCount() != 0 {
		t.Fatalf("expected 0 active outages after recovery")
	}

	hist := st.History("TR*ZES*E1")
	if len(hist) != 2 {
		t.Fatalf("expected 2 history events, got %d", len(hist))
	}
	outages := st.Outages("TR*ZES*E1", t1)
	if len(outages) != 1 || outages[0].Duration != 3*time.Hour || outages[0].Open {
		t.Fatalf("unexpected outage record: %+v", outages)
	}
}

func TestSimultaneousSessionsAndArrivalProfiles(t *testing.T) {
	st := NewStore(180 * 24 * time.Hour)
	ist := time.FixedZone("Europe/Istanbul", 3*3600)
	sampleTime := time.Date(2026, 7, 17, 14, 15, 0, 0, ist) // Friday 14:xx local, summer peak

	batch, err := st.RecordSimultaneousSessions("OKSIJEN-O5-SOUTH", sampleTime, []SessionPower{
		{SessionID: "S1", EvseUID: "E1", DeliveredKW: 90},
		{SessionID: "S2", EvseUID: "E2", DeliveredKW: 85},
	})
	if err != nil {
		t.Fatal(err)
	}
	if batch.SessionCount != 2 || batch.TotalPowerKW != 175 || batch.AveragePowerKW != 87.5 {
		t.Fatalf("unexpected batch stats: %+v", batch)
	}

	for i := 0; i < 2; i++ {
		if err := st.RecordOccupancy(OccupancySample{
			GroupID:     "OKSIJEN-O5-SOUTH",
			ObservedAt:  sampleTime.Add(time.Duration(i*7) * 24 * time.Hour),
			Occupied:    3 + i,
			Capacity:    4,
			Peak:        true,
			ArrivalWait: time.Duration(10+i*4) * time.Minute,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RecordOccupancy(OccupancySample{
		GroupID:     "OKSIJEN-O5-SOUTH",
		ObservedAt:  time.Date(2026, 11, 6, 14, 15, 0, 0, ist), // Friday 14:xx normal
		Occupied:    1,
		Capacity:    4,
		Peak:        false,
		ArrivalWait: 2 * time.Minute,
	}); err != nil {
		t.Fatal(err)
	}

	profiles := st.BuildArrivalProfiles("OKSIJEN-O5-SOUTH", ist)
	if len(profiles) != 2 {
		t.Fatalf("expected 2 profile buckets (normal vs peak), got %d", len(profiles))
	}
	// Normal comes before Peak in sort order
	if profiles[0].Key.Peak || profiles[0].AvgOccupancyRatio != 0.25 || profiles[0].AvgArrivalWait != 2*time.Minute {
		t.Fatalf("unexpected normal profile: %+v", profiles[0])
	}
	if !profiles[1].Key.Peak || profiles[1].Samples != 2 || profiles[1].AvgArrivalWait != 12*time.Minute {
		t.Fatalf("unexpected peak profile: %+v", profiles[1])
	}
}
