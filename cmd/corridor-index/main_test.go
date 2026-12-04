package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden file")

// The sample EVSEs are fictional and sit near the draft v0 geometry; the golden file pins the output format.
func TestIndexAgainstGolden(t *testing.T) {
	var out bytes.Buffer
	args := []string{
		"--evse", "../../testdata/evse-sample.json",
		"--geometries", "../../corridor/geometries/v0",
		"--clusters", "../../corridor/clusters.json",
	}
	if err := run(args, &out); err != nil {
		t.Fatal(err)
	}
	golden := "../../testdata/index-sample.golden.json"
	if *update {
		if err := os.WriteFile(golden, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("output differs from %s; run go test ./cmd/... -update after checking the change.\n%s", golden, out.String())
	}
}

func TestEvseFlagIsRequired(t *testing.T) {
	if err := run(nil, &bytes.Buffer{}); err == nil {
		t.Fatal("want an error without --evse")
	}
}

func TestRunWritesOutputFile(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "index.json")
	args := []string{
		"--evse", "../../testdata/evse-sample.json",
		"--geometries", "../../corridor/geometries/v0",
		"--clusters", "../../corridor/clusters.json",
		"--out", outPath,
	}
	if err := run(args, &bytes.Buffer{}); err != nil {
		t.Fatalf("run to file: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read output file: %v", err)
	}
	want, err := os.ReadFile("../../testdata/index-sample.golden.json")
	if err != nil {
		t.Fatalf("read golden file: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("file output differs from golden")
	}
}

func TestRunErrorPaths(t *testing.T) {
	badJSON := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badJSON, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	badRecord := filepath.Join(t.TempDir(), "bad-record.json")
	if err := os.WriteFile(badRecord, []byte(`[{"evse_uid":""}]`), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{name: "unknown flag", args: []string{"--unknown-flag"}},
		{name: "missing evse file", args: []string{"--evse", filepath.Join(t.TempDir(), "missing.json")}},
		{name: "invalid evse json", args: []string{"--evse", badJSON}},
		{
			name: "missing geometries dir",
			args: []string{
				"--evse", "../../testdata/evse-sample.json",
				"--geometries", filepath.Join(t.TempDir(), "no-geom"),
				"--clusters", "../../corridor/clusters.json",
			},
		},
		{
			name: "missing clusters file",
			args: []string{
				"--evse", "../../testdata/evse-sample.json",
				"--geometries", "../../corridor/geometries/v0",
				"--clusters", filepath.Join(t.TempDir(), "no-clusters.json"),
			},
		},
		{
			name: "invalid evse record",
			args: []string{
				"--evse", badRecord,
				"--geometries", "../../corridor/geometries/v0",
				"--clusters", "../../corridor/clusters.json",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := run(tc.args, &bytes.Buffer{}); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
