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

func TestStatusChangeValidationOutagesAndPruning(t *testing.T) {
	st := NewStore(24 * time.Hour)
	t0 := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)

	if err := st.RecordStatusChange("", "OUTOFORDER", "OCPI_PUSH", t0, ""); err == nil {
		t.Fatal("expected error when evse_uid is empty")
	}
	if err := st.RecordStatusChange("E1", "OUTOFORDER", "OCPI_PUSH", time.Time{}, ""); err == nil {
		t.Fatal("expected error when occurred_at is zero")
	}

	// Open fault on E2 and E1 at the same timestamp, plus duplicate fault on E1
	if err := st.RecordStatusChange("E2", "INOPERATIVE", "OCPI_PUSH", t0, "fault"); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordStatusChange("E1", "OUTOFORDER", "OCPI_PUSH", t0, "fault1"); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordStatusChange("E1", "INOPERATIVE", "OCPI_PUSH", t0.Add(10*time.Minute), "still faulted"); err != nil {
		t.Fatal(err)
	}

	// Query open outages with now before start -> duration stays 0; tie-break by EvseUID
	early := st.Outages("", t0.Add(-5*time.Minute))
	if len(early) != 2 || early[0].EvseUID != "E1" || early[1].EvseUID != "E2" || early[0].Duration != 0 {
		t.Fatalf("unexpected early outages: %+v", early)
	}

	// Query open outages 45 minutes later
	mid := st.Outages("", t0.Add(45*time.Minute))
	if len(mid) != 2 || !mid[0].Open || mid[0].Duration != 45*time.Minute {
		t.Fatalf("unexpected active outages: %+v", mid)
	}

	// Recover E2 with timestamp earlier than StartedAt -> clamped to 0 duration
	if err := st.RecordStatusChange("E2", "AVAILABLE", "OCPI_PUSH", t0.Add(-1*time.Minute), "skewed clock"); err != nil {
		t.Fatal(err)
	}
	e2Outages := st.Outages("E2", t0.Add(time.Hour))
	if len(e2Outages) != 1 || e2Outages[0].Open || e2Outages[0].Duration != 0 {
		t.Fatalf("expected closed 0-duration outage for E2, got %+v", e2Outages)
	}

	// Add a newer event on E1 and prune records older than 24h from t0+48h
	tRecent := t0.Add(47 * time.Hour)
	if err := st.RecordStatusChange("E1", "AVAILABLE", "OCPI_PUSH", tRecent, "recovered"); err != nil {
		t.Fatal(err)
	}
	removed := st.PruneBefore(t0.Add(48 * time.Hour))
	if removed != 4 {
		t.Fatalf("expected 4 pruned status changes, got %d", removed)
	}
	if len(st.History("E2")) != 0 {
		t.Fatalf("expected E2 history fully pruned, got %+v", st.History("E2"))
	}
	if len(st.History("E1")) != 1 {
		t.Fatalf("expected 1 retained status change for E1, got %+v", st.History("E1"))
	}
}

func TestSimultaneousSessionsAndOccupancyEdgeCases(t *testing.T) {
	st := NewStore(0)
	t0 := time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)

	if _, err := st.RecordSimultaneousSessions("", t0, nil); err == nil {
		t.Fatal("expected error for empty group_id")
	}
	if _, err := st.RecordSimultaneousSessions("G1", t0, []SessionPower{{SessionID: "S1", DeliveredKW: -5}}); err == nil {
		t.Fatal("expected error for negative delivered_kw")
	}
	emptyBatch, err := st.RecordSimultaneousSessions("G1", t0, nil)
	if err != nil || emptyBatch.AveragePowerKW != 0 || emptyBatch.SessionCount != 0 {
		t.Fatalf("unexpected empty batch: %+v err=%v", emptyBatch, err)
	}

	gotSamples := st.GroupPowerSamples("G1")
	if len(gotSamples) != 1 || gotSamples[0].GroupID != "G1" {
		t.Fatalf("unexpected group power samples: %+v", gotSamples)
	}
	gotSamples[0].GroupID = "MUTATED"
	if st.GroupPowerSamples("G1")[0].GroupID != "G1" {
		t.Fatal("GroupPowerSamples should return an isolated copy")
	}

	if err := st.RecordOccupancy(OccupancySample{GroupID: "G1", ObservedAt: t0, Capacity: 0}); err == nil {
		t.Fatal("expected error for non-positive capacity")
	}

	// Occupied > Capacity clamps ratio to 1.0, nil location defaults to Europe/Istanbul (UTC+3),
	// and multiple weekdays/hours verify deterministic sorting.
	samples := []OccupancySample{
		{GroupID: "G1", ObservedAt: time.Date(2026, 7, 19, 10, 0, 0, 0, time.UTC), Occupied: 5, Capacity: 4, Peak: true, ArrivalWait: 6 * time.Minute},
		{GroupID: "G1", ObservedAt: time.Date(2026, 7, 18, 9, 0, 0, 0, time.UTC), Occupied: 2, Capacity: 4, Peak: false, ArrivalWait: 2 * time.Minute},
		{GroupID: "G1", ObservedAt: time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC), Occupied: 4, Capacity: 4, Peak: false, ArrivalWait: 4 * time.Minute},
	}
	for _, smp := range samples {
		if err := st.RecordOccupancy(smp); err != nil {
			t.Fatal(err)
		}
	}
	profiles := st.BuildArrivalProfiles("G1", nil)
	if len(profiles) != 3 {
		t.Fatalf("expected 3 arrival profiles, got %d", len(profiles))
	}
	// Sunday (Weekday 0) comes before Saturday (Weekday 6); ratio clamped to 1.0
	if profiles[0].Key.Weekday != time.Sunday || profiles[0].Key.Hour != 13 || profiles[0].AvgOccupancyRatio != 1.0 {
		t.Fatalf("unexpected first profile: %+v", profiles[0])
	}
	if profiles[1].Key.Weekday != time.Saturday || profiles[1].Key.Hour != 12 || profiles[2].Key.Hour != 15 {
		t.Fatalf("unexpected Saturday hour ordering: %+v", profiles[1:])
	}
}
