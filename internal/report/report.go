// Package report derives per-case scores, paired verdicts, trigger metrics
// and diagnostics from stored results and renders them.
package report

import (
	"iter"
	"slices"
	"time"

	"github.com/myoo-ai/eval/internal/result"
)

// Seed seeds every bootstrap in a report, so the same results always give
// the same intervals.
const Seed = 20261126

// MaxFailedGrades caps Diagnostics.FailedGrades.
const MaxFailedGrades = 50

// MinCases is the number of paired cases a comparison needs before its
// verdict can be anything but inconclusive. Intervals are still computed
// from 2 cases on.
const MinCases = 5

// Report is everything Build derives from one result set. All fields
// marshal to JSON.
type Report struct {
	Suite     string    `json:"suite"`
	Started   time.Time `json:"started,omitzero"`
	Finished  time.Time `json:"finished,omitzero"`
	Partial   string    `json:"partial,omitempty"`
	CostUSD   float64   `json:"cost_usd"`
	Margin    float64   `json:"margin"`
	Harnesses []string  `json:"harnesses"`
	Arms      []string  `json:"arms"`
	// Treatment is the first arm, the others are its baselines.
	Treatment string         `json:"treatment"`
	Status    map[string]int `json:"status"`
	// Limits counts scored runs by the limit that ended their last try,
	// with a key for every limit.
	Limits           map[string]int    `json:"limits"`
	Cells            []Cell            `json:"cells"`
	Comparisons      []Comparison      `json:"comparisons"`
	SkillComparisons []Comparison      `json:"skill_comparisons"`
	Tries            []TryStats        `json:"tries"`
	Triggers         []Trigger         `json:"triggers,omitempty"`
	Efficiency       []Efficiency      `json:"efficiency"`
	Dimensions       []DimensionScores `json:"dimensions"`
	Diagnostics      Diagnostics       `json:"diagnostics"`
}

type cellKey struct{ caseName, harness, arm string }

// index groups runs by case, harness and arm in the order of the results.
type index struct {
	res       *result.Results
	cases     []result.Case
	harnesses []string
	arms      []string
	runs      map[cellKey][]*result.Run
}

func newIndex(res *result.Results) *index {
	ix := &index{
		res:       res,
		cases:     slices.Clone(res.Cases),
		harnesses: slices.Clone(res.Harnesses),
		arms:      slices.Clone(res.Arms),
		runs:      map[cellKey][]*result.Run{},
	}
	known := map[string]bool{}
	for _, c := range res.Cases {
		known[c.Name] = true
	}
	for i := range res.Runs {
		r := &res.Runs[i]
		if !known[r.Case] {
			known[r.Case] = true
			ix.cases = append(ix.cases, result.Case{Name: r.Case})
		}
		if !slices.Contains(ix.harnesses, r.Harness) {
			ix.harnesses = append(ix.harnesses, r.Harness)
		}
		if !slices.Contains(ix.arms, r.Arm) {
			ix.arms = append(ix.arms, r.Arm)
		}
		k := cellKey{r.Case, r.Harness, r.Arm}
		ix.runs[k] = append(ix.runs[k], r)
	}
	for _, rs := range ix.runs {
		slices.SortStableFunc(rs, func(a, b *result.Run) int { return a.Index - b.Index })
	}
	return ix
}

// cells yields every cell that has runs, ordered like ix.cases with the
// harnesses and arms nested inside.
func (ix *index) cells() iter.Seq2[cellKey, []*result.Run] {
	return func(yield func(cellKey, []*result.Run) bool) {
		for _, c := range ix.cases {
			for _, h := range ix.harnesses {
				for _, a := range ix.arms {
					k := cellKey{c.Name, h, a}
					if runs := ix.runs[k]; len(runs) > 0 && !yield(k, runs) {
						return
					}
				}
			}
		}
	}
}

// scored returns the runs of one harness and arm with Status ok, over the
// cases keep accepts in case order. A nil keep accepts every case.
func (ix *index) scored(harness, arm string, keep func(result.Case) bool) []*result.Run {
	var out []*result.Run
	for _, c := range ix.cases {
		if keep != nil && !keep(c) {
			continue
		}
		for _, r := range ix.runs[cellKey{c.Name, harness, arm}] {
			if r.Scored() {
				out = append(out, r)
			}
		}
	}
	return out
}

// isTask reports whether c is graded on its outcome, every kind but
// trigger.
func isTask(c result.Case) bool { return c.Kind != "trigger" }

// Build computes a report from res. Only runs with status ok enter scores.
// The other statuses are counted per cell and in Report.Status.
func Build(res *result.Results) *Report {
	ix := newIndex(res)
	r := &Report{
		Suite:     res.Suite,
		Started:   res.Started,
		Finished:  res.Finished,
		Partial:   res.Partial,
		CostUSD:   res.CostUSD,
		Margin:    res.Margin,
		Harnesses: ix.harnesses,
		Arms:      ix.arms,
		Status:    map[string]int{},
		Limits:    map[string]int{result.LimitTimeout: 0, result.LimitTokens: 0},
	}
	if len(ix.arms) > 0 {
		r.Treatment = ix.arms[0]
	}
	for _, run := range res.Runs {
		r.Status[run.Status]++
		if run.Scored() && run.Limit != "" {
			r.Limits[run.Limit]++
		}
	}
	r.Cells = buildCells(ix)
	r.Comparisons, r.SkillComparisons = buildComparisons(ix, r.Cells, r.Treatment, res.Margin)
	r.Tries = buildTries(ix, r.Treatment)
	warnTryDirections(r.Comparisons, r.Tries)
	r.Triggers = buildTriggers(ix)
	r.Efficiency = buildEfficiency(ix, r.Treatment)
	r.Dimensions = buildDimensions(ix)
	r.Diagnostics = buildDiagnostics(ix)
	return r
}

func ratio(num, den int) float64 {
	if den == 0 {
		return 0
	}
	return float64(num) / float64(den)
}
