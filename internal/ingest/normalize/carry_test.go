package normalize

import (
	"testing"

	"fcuny.net/cpuids/internal/dataset"
)

const (
	oldCommit = "1111111111111111111111111111111111111111"
	oldTime   = "2026-01-01T00:00:00Z"
	newCommit = "2222222222222222222222222222222222222222"
	newTime   = "2026-02-02T00:00:00Z"
)

func row(id, name string, commit, at string) dataset.Row {
	return dataset.Row{
		ID: id, Vendor: "AuthenticAMD", Arch: dataset.ArchX86,
		Family: dataset.IntPtr(25), Model: dataset.IntPtr(1),
		Name: name, MicroarchCodename: "Zen 3", Segment: dataset.SegmentServer,
		Provenance: dataset.Provenance{
			SourceRepo: "example/repo", SourcePath: "table.h",
			SourceCommit: commit, IngestedAt: at,
			Confidence: dataset.ConfidenceExact,
		},
	}
}

func carry(t *testing.T, prev *dataset.File, next []dataset.Row) (dataset.File, int) {
	t.Helper()
	f := dataset.File{Models: next}
	n, err := CarryProvenance(prev, &f)
	if err != nil {
		t.Fatalf("CarryProvenance: %v", err)
	}
	return f, n
}

func assertStamps(t *testing.T, r dataset.Row, commit, at string) {
	t.Helper()
	if r.Provenance.SourceCommit != commit || r.Provenance.IngestedAt != at {
		t.Errorf("%s: stamps = (%s, %s), want (%s, %s)",
			r.ID, r.Provenance.SourceCommit, r.Provenance.IngestedAt, commit, at)
	}
}

func TestCarryProvenanceKeepsStampsOnUnchangedRow(t *testing.T) {
	prev := &dataset.File{Models: []dataset.Row{row("amd-25-1", "Milan", oldCommit, oldTime)}}
	got, n := carry(t, prev, []dataset.Row{row("amd-25-1", "Milan", newCommit, newTime)})
	if n != 1 {
		t.Errorf("carried = %d, want 1", n)
	}
	assertStamps(t, got.Models[0], oldCommit, oldTime)
}

func TestCarryProvenanceRestampsChangedRows(t *testing.T) {
	cases := map[string]func(r *dataset.Row){
		"name":        func(r *dataset.Row) { r.Name = "Milan-X" },
		"segment":     func(r *dataset.Row) { r.Segment = dataset.SegmentClient },
		"aliases":     func(r *dataset.Row) { r.Aliases = []string{"EPYC 7003"} },
		"confidence":  func(r *dataset.Row) { r.Provenance.Confidence = dataset.ConfidenceInferred },
		"source_repo": func(r *dataset.Row) { r.Provenance.SourceRepo = "other/repo" },
		"source_path": func(r *dataset.Row) { r.Provenance.SourcePath = "other.h" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			prev := &dataset.File{Models: []dataset.Row{row("amd-25-1", "Milan", oldCommit, oldTime)}}
			next := row("amd-25-1", "Milan", newCommit, newTime)
			mutate(&next)
			got, n := carry(t, prev, []dataset.Row{next})
			if n != 0 {
				t.Errorf("carried = %d, want 0", n)
			}
			assertStamps(t, got.Models[0], newCommit, newTime)
		})
	}
}

func TestCarryProvenanceNewRowKeepsRunStamps(t *testing.T) {
	prev := &dataset.File{Models: []dataset.Row{row("amd-25-1", "Milan", oldCommit, oldTime)}}
	got, n := carry(t, prev, []dataset.Row{
		row("amd-25-1", "Milan", newCommit, newTime),
		row("amd-25-17", "Genoa", newCommit, newTime),
	})
	if n != 1 {
		t.Errorf("carried = %d, want 1", n)
	}
	assertStamps(t, got.Models[0], oldCommit, oldTime)
	assertStamps(t, got.Models[1], newCommit, newTime)
}

func TestCarryProvenanceWithoutPreviousFile(t *testing.T) {
	for name, prev := range map[string]*dataset.File{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			got, n := carry(t, prev, []dataset.Row{row("amd-25-1", "Milan", newCommit, newTime)})
			if n != 0 {
				t.Errorf("carried = %d, want 0", n)
			}
			assertStamps(t, got.Models[0], newCommit, newTime)
		})
	}
}
