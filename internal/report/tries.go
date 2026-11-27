package report

import (
	"fmt"

	"github.com/myoo-ai/eval/internal/result"
)

// TryRates summarizes how runs fared across their tries.
type TryRates struct {
	// FirstPass is the share of runs that passed on the first try.
	FirstPass float64 `json:"first_pass_rate"`
	// FinalPass is the share of runs whose final grades passed.
	FinalPass float64 `json:"final_pass_rate"`
	// Tries is the mean number of tries per run.
	Tries float64 `json:"tries"`
	// PassTry is the mean try that passing runs passed on, 0 when no run
	// passed.
	PassTry float64 `json:"pass_try"`
}

func (t TryRates) minus(o TryRates) TryRates {
	return TryRates{
		FirstPass: t.FirstPass - o.FirstPass,
		FinalPass: t.FinalPass - o.FinalPass,
		Tries:     t.Tries - o.Tries,
		PassTry:   t.PassTry - o.PassTry,
	}
}

// TryStats is how the scored task runs of one harness and arm fared across
// tries. Verdicts stay on final outcome scores, these rates only add
// context.
type TryStats struct {
	Harness     string `json:"harness"`
	Arm         string `json:"arm"`
	Runs        int    `json:"runs"`
	FirstPassed int    `json:"first_passed"`
	Passed      int    `json:"passed"`
	// Timeouts and TokenLimits count runs whose last try ran past the
	// timeout or the token limit.
	Timeouts    int      `json:"timeouts"`
	TokenLimits int      `json:"token_limits"`
	Rates       TryRates `json:"rates"`
	// TreatmentDelta is the treatment's rates minus this arm's rates, zero
	// for the treatment. Its PassTry stays zero unless both arms have a
	// passing run.
	TreatmentDelta TryRates `json:"treatment_delta"`
}

func buildTries(ix *index, treatment string) []TryStats {
	var out []TryStats
	for _, h := range ix.harnesses {
		start := len(out)
		for _, a := range ix.arms {
			if runs := ix.scored(h, a, isTask); len(runs) > 0 {
				out = append(out, tryStats(h, a, runs))
			}
		}
		treat := findTries(out[start:], h, treatment)
		if treat == nil {
			continue
		}
		for i := start; i < len(out); i++ {
			o := &out[i]
			if o.Arm == treatment {
				continue
			}
			o.TreatmentDelta = treat.Rates.minus(o.Rates)
			if treat.Passed == 0 || o.Passed == 0 {
				o.TreatmentDelta.PassTry = 0
			}
		}
	}
	return out
}

func tryStats(harness, arm string, runs []*result.Run) TryStats {
	s := TryStats{Harness: harness, Arm: arm, Runs: len(runs)}
	var tries, passTries int
	for _, r := range runs {
		tries += tryCount(r)
		if p := passTry(r); p > 0 {
			s.Passed++
			passTries += p
			if p == 1 {
				s.FirstPassed++
			}
		}
		switch r.Limit {
		case result.LimitTimeout:
			s.Timeouts++
		case result.LimitTokens:
			s.TokenLimits++
		}
	}
	s.Rates = TryRates{
		FirstPass: ratio(s.FirstPassed, s.Runs),
		FinalPass: ratio(s.Passed, s.Runs),
		Tries:     ratio(tries, s.Runs),
		PassTry:   ratio(passTries, s.Passed),
	}
	return s
}

func findTries(stats []TryStats, harness, arm string) *TryStats {
	for i := range stats {
		if stats[i].Harness == harness && stats[i].Arm == arm {
			return &stats[i]
		}
	}
	return nil
}

// warnTryDirections warns on every comparison over all cases whose arms
// differ in first-try and final pass rate in opposite directions, such as
// a treatment that passes more often in the end but less often at once.
func warnTryDirections(comps []Comparison, tries []TryStats) {
	for i := range comps {
		c := &comps[i]
		t, b := findTries(tries, c.Harness, c.Treatment), findTries(tries, c.Harness, c.Baseline)
		if t == nil || b == nil {
			continue
		}
		d := t.Rates.minus(b.Rates)
		if d.FirstPass*d.FinalPass < 0 {
			c.Warnings = append(c.Warnings, fmt.Sprintf("first-try pass rate %+.0f%% and final pass rate %+.0f%% point in opposite directions",
				100*d.FirstPass, 100*d.FinalPass))
		}
	}
}
