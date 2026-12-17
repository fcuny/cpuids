package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fcuny.net/cpuids/internal/dataset"
)

const curatedAMD = `{"entries":[
	{"family":25,"model":1,"name":"Milan","microarch":"Zen 3","segment":"server","release_year":2021},
	{"family":25,"model":17,"name":"Genoa","microarch":"Zen 4","segment":"server","release_year":2022},
	{"family":25,"model":33,"name":"Vermeer","microarch":"Zen 3","segment":"client","release_year":2020}
]}`

const sourcesYAML = `sources:
  - id: amd
    repo: ""
    ref: ""
    path: amd_families.json
    parser: amd
    last_seen_commit: ""
`

func setup(t *testing.T) (root string, opt Options) {
	t.Helper()
	root = t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("amd_families.json", curatedAMD)
	write("sources.yaml", sourcesYAML)
	write("overrides.yaml", "overrides: {}\n")

	opt = Options{
		SourcesPath:   filepath.Join(root, "sources.yaml"),
		OverridesPath: filepath.Join(root, "overrides.yaml"),
		StatePath:     filepath.Join(root, ".ingest", "state.json"),
		DataPath:      filepath.Join(root, "data", "cpu_models.json"),
		SQLPath:       filepath.Join(root, "build", "cpu_models.sql"),
		DBPath:        filepath.Join(root, "build", "cpu_models.db"),
		RepoRoot:      root,
		Offline:       true,
		Now:           time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC),
	}
	return root, opt
}

func TestRunOfflineWritesValidDataset(t *testing.T) {
	_, opt := setup(t)

	res, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Wrote || res.RecordCount != 3 {
		t.Fatalf("unexpected result: %+v", res)
	}

	b, err := os.ReadFile(opt.DataPath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := dataset.Parse(b)
	if err != nil {
		t.Fatalf("output JSON does not parse: %v", err)
	}
	if err := dataset.Validate(f); err != nil {
		t.Fatalf("output JSON invalid: %v", err)
	}

	sql, err := os.ReadFile(opt.SQLPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sql), "CREATE TABLE cpu_models") || !strings.Contains(string(sql), "amd-25-17") {
		t.Error("SQL script missing expected content")
	}

	// Second run with no changes is a clean no-op.
	res2, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if res2.Wrote {
		t.Errorf("second run rewrote unchanged data: %+v", res2)
	}
}

// A run that adds one row and edits another must only restamp those two:
// every untouched row keeps the provenance it was committed with, so the
// diff a reviewer sees is the data change and nothing else.
func TestRunCarriesProvenanceForUnchangedRows(t *testing.T) {
	root, opt := setup(t)
	first := opt.Now
	if _, err := Run(context.Background(), opt); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	const updatedAMD = `{"entries":[
	{"family":25,"model":1,"name":"Milan","microarch":"Zen 3","segment":"server","release_year":2021},
	{"family":25,"model":17,"name":"Genoa","microarch":"Zen 4","segment":"server","release_year":2023},
	{"family":25,"model":33,"name":"Vermeer","microarch":"Zen 3","segment":"client","release_year":2020},
	{"family":26,"model":2,"name":"Turin","microarch":"Zen 5","segment":"server","release_year":2024}
]}`
	if err := os.WriteFile(filepath.Join(root, "amd_families.json"), []byte(updatedAMD), 0o644); err != nil {
		t.Fatal(err)
	}
	opt.Now = first.Add(48 * time.Hour)
	res, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if !res.Wrote {
		t.Fatalf("second run did not write: %+v", res)
	}

	b, err := os.ReadFile(opt.DataPath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := dataset.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	firstStamp := first.UTC().Format(time.RFC3339)
	secondStamp := opt.Now.UTC().Format(time.RFC3339)
	want := map[string]string{
		"amd-25-1":  firstStamp,  // unchanged
		"amd-25-33": firstStamp,  // unchanged
		"amd-25-17": secondStamp, // release_year edited
		"amd-26-2":  secondStamp, // new
	}
	for _, r := range f.Models {
		if got := r.Provenance.IngestedAt; got != want[r.ID] {
			t.Errorf("%s: ingested_at = %s, want %s", r.ID, got, want[r.ID])
		}
	}
	if f.Manifest.GeneratedAt != secondStamp {
		t.Errorf("manifest generated_at = %s, want %s", f.Manifest.GeneratedAt, secondStamp)
	}
}

func TestRunWarnsWhenCommittedFileDoesNotParse(t *testing.T) {
	_, opt := setup(t)
	if err := os.MkdirAll(filepath.Dir(opt.DataPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opt.DataPath, []byte(`{"unknown_field": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Wrote {
		t.Errorf("run did not write: %+v", res)
	}
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "provenance not carried over") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a carry-over warning, got %v", res.Warnings)
	}
}

func TestCanaryTripsOnCountDrop(t *testing.T) {
	_, opt := setup(t)
	if err := os.MkdirAll(filepath.Dir(opt.StatePath), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := State{LastCounts: map[string]int{"amd": 100}, LastCommits: map[string]string{}}
	if err := seed.Save(opt.StatePath); err != nil {
		t.Fatal(err)
	}

	_, err := Run(context.Background(), opt)
	if err == nil || !strings.Contains(err.Error(), "canary") {
		t.Fatalf("expected canary error, got %v", err)
	}
	if _, statErr := os.Stat(opt.DataPath); statErr == nil {
		t.Error("canary failure must not write output")
	}
}

// A source can be re-fetched at a newer upstream commit and still parse to
// byte-identical records (PR #17: util-linux/util-linux advanced but the
// ARM table it was pinned to didn't change). That's provenance churn, not a
// real data change, and must not be reported as one.
func TestNormalizeManifestNoiseIgnoresProvenanceChurn(t *testing.T) {
	const before = `{
  "manifest": {
    "generated_at": "2026-09-18T23:18:49Z",
    "sources": [
      {
        "repo": "util-linux/util-linux",
        "commit": "4b53cfd3024cda66bc62a39e9a1ae2e465a93087"
      }
    ]
  },
  "models": [
    {
      "id": "arm-1-1",
      "provenance": {
        "source_commit": "4b53cfd3024cda66bc62a39e9a1ae2e465a93087",
        "ingested_at": "2026-09-18T23:18:49Z"
      }
    }
  ]
}`
	const after = `{
  "manifest": {
    "generated_at": "2026-10-02T12:43:41Z",
    "sources": [
      {
        "repo": "util-linux/util-linux",
        "commit": "6506d607a0d6cfeb3e9e4de1d9f20cadafafb1d6"
      }
    ]
  },
  "models": [
    {
      "id": "arm-1-1",
      "provenance": {
        "source_commit": "6506d607a0d6cfeb3e9e4de1d9f20cadafafb1d6",
        "ingested_at": "2026-10-02T12:43:41Z"
      }
    }
  ]
}`
	if !bytes.Equal(normalizeManifestNoise([]byte(before)), normalizeManifestNoise([]byte(after))) {
		t.Error("provenance-only churn (timestamps + source commit) must normalize to the same bytes")
	}

	const realChange = `{
  "manifest": {"generated_at": "2026-10-02T12:43:41Z", "sources": []},
  "models": [{"id": "arm-1-1", "name": "Renamed", "provenance": {"ingested_at": "2026-10-02T12:43:41Z"}}]
}`
	if bytes.Equal(normalizeManifestNoise([]byte(before)), normalizeManifestNoise([]byte(realChange))) {
		t.Error("an actual data change must not be normalized away")
	}
}

func TestOfflineRejectsRemoteSource(t *testing.T) {
	root, opt := setup(t)
	remote := `sources:
  - id: intel
    repo: torvalds/linux
    ref: master
    path: arch/x86/include/asm/intel-family.h
    parser: intel
    last_seen_commit: ""
`
	if err := os.WriteFile(filepath.Join(root, "sources.yaml"), []byte(remote), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), opt); err == nil {
		t.Error("offline run should refuse a remote source")
	}
}
