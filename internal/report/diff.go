package report

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/myoo-ai/eval/internal/result"
)

// Source identifies one side of a Diff.
type Source struct {
	Suite   string    `json:"suite"`
	Started time.Time `json:"started,omitzero"`
}

// DiffRow is the change of one cell (see Cell) from the older to the newer
// results. Outcome fields are set only when HasOutcome is true, both sides
// then had scored runs with outcome grades.
type DiffRow struct {
	Case       string  `json:"case"`
	Harness    string  `json:"harness"`
	Arm        string  `json:"arm"`
	HasOutcome bool    `json:"has_outcome"`
	OldOutcome float64 `json:"old_outcome"`
	NewOutcome float64 `json:"new_outcome"`
	Outcome    float64 `json:"outcome_delta"`
	OldPass    float64 `json:"old_pass_rate"`
	NewPass    float64 `json:"new_pass_rate"`
	Pass       float64 `json:"pass_rate_delta"`
}

// Diff compares 2 result sets. Rows are sorted with the largest regression
// first.
type Diff struct {
	Newer Source `json:"newer"`
	Older Source `json:"older"`
	// Drift lists provenance differences that allowDrift let through.
	Drift []string  `json:"drift,omitempty"`
	Rows  []DiffRow `json:"rows"`
}

// Compare diffs the cells of newer against older, for arms present in both
// and cells with scored runs on both sides. Some provenance fields of a
// harness are pinned, the harness version and binary hash plus the model.
// When one of them differs, Compare returns an error naming the field
// unless allowDrift is set.
func Compare(newer, older *result.Results, allowDrift bool) (*Diff, error) {
	drift := provenanceDrift(newer, older)
	if len(drift) > 0 && !allowDrift {
		errs := make([]error, len(drift))
		for i, d := range drift {
			errs[i] = errors.New(d)
		}
		return nil, fmt.Errorf("compare results with drifted provenance, allow drift to override: %w", errors.Join(errs...))
	}
	d := &Diff{
		Newer: Source{Suite: newer.Suite, Started: newer.Started},
		Older: Source{Suite: older.Suite, Started: older.Started},
		Drift: drift,
	}
	oldCells := map[cellKey]Cell{}
	for _, c := range buildCells(newIndex(older)) {
		oldCells[cellKey{c.Case, c.Harness, c.Arm}] = c
	}
	for _, n := range buildCells(newIndex(newer)) {
		if !slices.Contains(older.Arms, n.Arm) || !slices.Contains(newer.Arms, n.Arm) {
			continue
		}
		o, ok := oldCells[cellKey{n.Case, n.Harness, n.Arm}]
		if !ok || o.Scored == 0 || n.Scored == 0 {
			continue
		}
		row := DiffRow{
			Case: n.Case, Harness: n.Harness, Arm: n.Arm,
			OldPass: o.PassRate, NewPass: n.PassRate, Pass: n.PassRate - o.PassRate,
		}
		if o.OutcomeRuns > 0 && n.OutcomeRuns > 0 {
			row.HasOutcome = true
			row.OldOutcome, row.NewOutcome, row.Outcome = o.Outcome, n.Outcome, n.Outcome-o.Outcome
		}
		d.Rows = append(d.Rows, row)
	}
	slices.SortStableFunc(d.Rows, func(a, b DiffRow) int {
		return cmp.Or(cmp.Compare(a.Outcome, b.Outcome), cmp.Compare(a.Pass, b.Pass),
			cmp.Compare(a.Case, b.Case), cmp.Compare(a.Harness, b.Harness), cmp.Compare(a.Arm, b.Arm))
	})
	return d, nil
}

func provenanceDrift(newer, older *result.Results) []string {
	var out []string
	for _, h := range slices.Sorted(maps.Keys(newer.Provenance)) {
		o, ok := older.Provenance[h]
		if !ok {
			continue
		}
		n := newer.Provenance[h]
		fields := []struct{ name, newer, older string }{
			{"version", n.Version, o.Version},
			{"binary_sha", n.BinarySHA, o.BinarySHA},
			{"model", n.Model, o.Model},
		}
		for _, f := range fields {
			if f.newer != f.older {
				out = append(out, fmt.Sprintf("harness %s %s changed from %q to %q", h, f.name, f.older, f.newer))
			}
		}
	}
	return out
}

// DiffText writes d for a terminal.
func DiffText(w io.Writer, d *Diff) error {
	return writeSections(w, "text diff", diffSections(d), false, "")
}

// DiffMarkdown writes d as Markdown.
func DiffMarkdown(w io.Writer, d *Diff) error {
	return writeSections(w, "markdown diff", diffSections(d), true, "Results diff")
}

func diffSections(d *Diff) []section {
	s := section{title: "Changes, largest regression first"}
	s.addLines(fmt.Sprintf("newer %s, older %s", sourceLabel(d.Newer), sourceLabel(d.Older)))
	for _, dr := range d.Drift {
		s.addLines("drift " + dr)
	}
	t := &table{
		head:  []string{"case", "harness", "arm", "old outcome", "new outcome", "d.outcome", "old pass", "new pass", "d.pass"},
		align: "lllrrrrrr",
	}
	for _, r := range d.Rows {
		oldO, newO, dO := "-", "-", "-"
		if r.HasOutcome {
			oldO, newO, dO = fmt.Sprintf("%.2f", r.OldOutcome), fmt.Sprintf("%.2f", r.NewOutcome), fmt.Sprintf("%+.2f", r.Outcome)
		}
		t.add(r.Case, r.Harness, r.Arm, oldO, newO, dO,
			fmt.Sprintf("%.0f%%", 100*r.OldPass), fmt.Sprintf("%.0f%%", 100*r.NewPass), fmt.Sprintf("%+.0f%%", 100*r.Pass))
	}
	s.addTable(t)
	if len(t.rows) == 0 {
		s.addLines("no case, harness and arm has scored runs on both sides")
	}
	return []section{s}
}

func sourceLabel(s Source) string {
	label := cmp.Or(s.Suite, "-")
	if !s.Started.IsZero() {
		label += " " + s.Started.UTC().Format(time.RFC3339)
	}
	return label
}
