package normalize

import (
	"bytes"
	"encoding/json"

	"fcuny.net/cpuids/internal/dataset"
)

// CarryProvenance copies source_commit and ingested_at from prev into next for
// every row whose content did not change, and returns the number of rows it
// carried over.
//
// A row is unchanged when prev holds a row with the same id that is identical
// in every field except those two stamps. Source repo, source path and
// confidence are part of that comparison, so a row that moves to another
// source or changes confidence counts as changed and keeps the stamps of the
// current run.
//
// Without this, every run restamps every row of a source, and a refresh that
// adds one row produces a diff touching hundreds. Carrying an older
// source_commit forward stays truthful: the fact was present at that commit
// and still is at the newer one.
func CarryProvenance(prev, next *dataset.File) (int, error) {
	if prev == nil || len(prev.Models) == 0 {
		return 0, nil
	}
	old := make(map[string]dataset.Row, len(prev.Models))
	for _, r := range prev.Models {
		old[r.ID] = r
	}

	carried := 0
	for i := range next.Models {
		row := &next.Models[i]
		was, ok := old[row.ID]
		if !ok {
			continue
		}
		same, err := sameContent(was, *row)
		if err != nil {
			return 0, err
		}
		if !same {
			continue
		}
		row.Provenance.SourceCommit = was.Provenance.SourceCommit
		row.Provenance.IngestedAt = was.Provenance.IngestedAt
		carried++
	}
	return carried, nil
}

// sameContent compares two rows as they would be written to disk, ignoring the
// per-run stamps. Comparing the JSON encoding matches what a reviewer sees in
// the diff: if the encodings differ, the file changes anyway.
func sameContent(a, b dataset.Row) (bool, error) {
	ja, err := json.Marshal(stripStamps(a))
	if err != nil {
		return false, err
	}
	jb, err := json.Marshal(stripStamps(b))
	if err != nil {
		return false, err
	}
	return bytes.Equal(ja, jb), nil
}

func stripStamps(r dataset.Row) dataset.Row {
	r.Provenance.SourceCommit = ""
	r.Provenance.IngestedAt = ""
	return r
}
