package report

import (
	"cmp"
	"fmt"

	"github.com/myoo-ai/eval/internal/result"
)

// Cell scores one case in one arm on one harness. Means and pass counts
// cover scored runs only (status ok).
type Cell struct {
	Case    string `json:"case"`
	Harness string `json:"harness"`
	Arm     string `json:"arm"`
	Runs    int    `json:"runs"`
	Scored  int    `json:"scored"`
	Errors  int    `json:"errors"`
	// Timeouts and TokenLimits count scored runs whose last try ran past
	// the timeout or the token limit. Those runs count as failed.
	Timeouts    int `json:"timeouts"`
	TokenLimits int `json:"token_limits"`
	Skipped     int `json:"skipped"`
	// Score is the mean of Run.Score.
	Score float64 `json:"score"`
	// Outcome is the mean outcome dimension over the OutcomeRuns scored runs
	// that have outcome grades.
	Outcome     float64 `json:"outcome"`
	OutcomeRuns int     `json:"outcome_runs"`
	Passed      int     `json:"passed"`
	PassRate    float64 `json:"pass_rate"`
	// FirstPassed counts scored runs that passed on the first try.
	FirstPassed   int     `json:"first_passed"`
	FirstPassRate float64 `json:"first_pass_rate"`
	// PassAll is pass^k, every scored run passed. PassAny is pass@k.
	PassAll bool `json:"pass_all"`
	PassAny bool `json:"pass_any"`
	// Flaky is set when some scored runs passed and others failed.
	Flaky bool `json:"flaky"`
	// RunErrors describes the runs that ended in error or hit a limit.
	RunErrors []string `json:"run_errors,omitempty"`
}

// Errored reports whether any run of the cell ended in error.
func (c *Cell) Errored() bool { return c.Errors > 0 }

func buildCells(ix *index) []Cell {
	var cells []Cell
	for k, runs := range ix.cells() {
		cells = append(cells, scoreCell(k.caseName, k.harness, k.arm, runs))
	}
	return cells
}

func scoreCell(caseName, harness, arm string, runs []*result.Run) Cell {
	c := Cell{Case: caseName, Harness: harness, Arm: arm, Runs: len(runs)}
	var score, outcome float64
	for _, r := range runs {
		switch r.Status {
		case result.StatusOK:
		case result.StatusSkipped:
			c.Skipped++
			continue
		default:
			c.Errors++
			c.RunErrors = append(c.RunErrors, runError(r))
			continue
		}
		c.Scored++
		score += r.Score
		if v, ok := r.Outcome(); ok {
			outcome += v
			c.OutcomeRuns++
		}
		if r.Pass {
			c.Passed++
		}
		if passTry(r) == 1 {
			c.FirstPassed++
		}
		c.countLimit(r)
	}
	c.Score = ratioF(score, c.Scored)
	c.Outcome = ratioF(outcome, c.OutcomeRuns)
	c.PassRate = ratio(c.Passed, c.Scored)
	c.FirstPassRate = ratio(c.FirstPassed, c.Scored)
	c.PassAll = c.Scored > 0 && c.Passed == c.Scored
	c.PassAny = c.Passed > 0
	c.Flaky = c.Passed > 0 && c.Passed < c.Scored
	return c
}

func (c *Cell) countLimit(r *result.Run) {
	switch r.Limit {
	case "":
		return
	case result.LimitTimeout:
		c.Timeouts++
	case result.LimitTokens:
		c.TokenLimits++
	}
	c.RunErrors = append(c.RunErrors, fmt.Sprintf("run %d hit the %s limit on try %d", r.Index+1, r.Limit, tryCount(r)))
}

// runError names the run by its 1-based number, as in run ids and paths.
func runError(r *result.Run) string {
	if r.Error == "" {
		return fmt.Sprintf("run %d %s", r.Index+1, r.Status)
	}
	return fmt.Sprintf("run %d %s: %s", r.Index+1, r.Status, oneLine(r.Error, 200))
}

// tryCount is the number of tries of r. A run that stores no tries, such
// as a trigger run, had a single one.
func tryCount(r *result.Run) int { return max(len(r.Tries), 1) }

// passTry is the 1-based try r passed on, 0 when the run failed. A passing
// run that stores no tries passed on its only try.
func passTry(r *result.Run) int {
	switch {
	case !r.Pass:
		return 0
	case len(r.Tries) == 0:
		return 1
	}
	return cmp.Or(r.PassedOnTry(), len(r.Tries))
}

func ratioF(sum float64, n int) float64 {
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
