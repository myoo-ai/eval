package report

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/stats"
)

// Text writes r for a terminal as plain ASCII with aligned columns,
// verdicts first.
func Text(w io.Writer, r *Report) error {
	return writeSections(w, "text report", reportSections(r), false, "")
}

// Markdown writes r as Markdown with headings and pipe tables.
func Markdown(w io.Writer, r *Report) error {
	return writeSections(w, "markdown report", reportSections(r), true, cmp.Or(r.Suite, "eval")+" report")
}

func reportSections(r *Report) []section {
	return []section{
		verdictSection(r),
		summarySection(r),
		caseSection(r),
		deltaSection(r),
		triesSection(r),
		triggerSection(r),
		efficiencySection(r),
		dimensionSection(r),
		diagnosticSection(r),
	}
}

func verdictSection(r *Report) section {
	s := section{title: "Verdicts"}
	t := &table{
		head:  []string{"verdict", "harness", "treatment", "baseline", "scope", "n", "delta", "95% CI", "90% CI", "mde"},
		align: "lllllrrrrr",
	}
	var warnings []string
	for _, c := range slices.Concat(r.Comparisons, r.SkillComparisons) {
		ci95, ci90, mde := "-", "-", "-"
		if c.N >= 2 {
			ci95, ci90, mde = fmtCI(c.CI95), fmtCI(c.CI90), fmt.Sprintf("%.3f", c.MDE)
		}
		t.add(c.Verdict, c.Harness, c.Treatment, c.Baseline, c.Scope(), fmt.Sprint(c.N), fmt.Sprintf("%+.3f", c.Mean), ci95, ci90, mde)
		for _, w := range c.Warnings {
			warnings = append(warnings, fmt.Sprintf("warning %s %s vs %s (%s): %s", c.Harness, c.Treatment, c.Baseline, c.Scope(), w))
		}
	}
	s.addTable(t)
	if len(t.rows) == 0 {
		s.addLines(fmt.Sprintf("no verdict, the results have %d arm(s) and a comparison needs 2", len(r.Arms)))
	}
	s.addLines(warnings...)
	return s
}

func summarySection(r *Report) section {
	s := section{title: "Summary"}
	arms := slices.Clone(r.Arms)
	if len(arms) > 0 {
		arms[0] += " (treatment)"
	}
	lines := []string{
		fmt.Sprintf("suite %s, harnesses %s, arms %s, margin %.3f", cmp.Or(r.Suite, "-"), strings.Join(r.Harnesses, " "), strings.Join(arms, " "), r.Margin),
		"runs " + statusLine(r.Status) + fmt.Sprintf(", cost $%.2f", r.CostUSD),
		fmt.Sprintf("scored runs ended by a limit %d timeout, %d tokens", r.Limits[result.LimitTimeout], r.Limits[result.LimitTokens]),
	}
	if r.Partial != "" {
		lines = append(lines, "partial results: "+r.Partial)
	}
	s.addLines(lines...)
	return s
}

func statusLine(m map[string]int) string {
	order := []string{result.StatusOK, result.StatusError, result.StatusSkipped}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(order, k) {
			order = append(order, k)
		}
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		parts = append(parts, fmt.Sprintf("%d %s", m[k], k))
	}
	return strings.Join(parts, ", ")
}

func caseSection(r *Report) section {
	s := section{title: "Cases"}
	t := &table{
		head:  []string{"case", "harness", "arm", "ok/runs", "score", "outcome", "pass", "first", "pass^k", "pass@k", "flaky", "err", "tmo", "tok", "skip"},
		align: "lllrrrrrlllrrrr",
	}
	for _, c := range r.Cells {
		outcome, score := "-", "-"
		if c.OutcomeRuns > 0 {
			outcome = fmt.Sprintf("%.2f", c.Outcome)
		}
		if c.Scored > 0 {
			score = fmt.Sprintf("%.2f", c.Score)
		}
		t.add(c.Case, c.Harness, c.Arm, fmt.Sprintf("%d/%d", c.Scored, c.Runs), score, outcome,
			fmt.Sprintf("%d/%d", c.Passed, c.Scored), fmt.Sprintf("%d/%d", c.FirstPassed, c.Scored),
			yesNo(c.PassAll), yesNo(c.PassAny), mark(c.Flaky, "flaky"),
			fmt.Sprint(c.Errors), fmt.Sprint(c.Timeouts), fmt.Sprint(c.TokenLimits), fmt.Sprint(c.Skipped))
	}
	s.addTable(t)
	if len(t.rows) > 0 {
		s.addLines("pass counts final grades, first counts runs that passed on the first try, tmo and tok count runs ended by the timeout or the token limit")
	}
	return s
}

func deltaSection(r *Report) section {
	s := section{title: "Per-case outcome deltas"}
	t := &table{head: []string{"harness", "case", "treatment", "baseline", "treat", "base", "delta"}, align: "llllrrr"}
	for _, c := range r.Comparisons {
		for _, d := range c.Cases {
			t.add(c.Harness, d.Case, c.Treatment, c.Baseline, fmt.Sprintf("%.2f", d.Treatment), fmt.Sprintf("%.2f", d.Baseline), fmt.Sprintf("%+.2f", d.Delta))
		}
	}
	s.addTable(t)
	return s
}

func triesSection(r *Report) section {
	s := section{title: "Tries"}
	t := &table{
		head:  []string{"harness", "arm", "runs", "first", "final", "tries", "pass try", "tmo", "tok", "d.first", "d.final", "d.tries", "d.pass try"},
		align: "llrrrrrrrrrrr",
	}
	for _, ts := range r.Tries {
		passTry := "-"
		if ts.Passed > 0 {
			passTry = fmt.Sprintf("%.2f", ts.Rates.PassTry)
		}
		row := []string{ts.Harness, ts.Arm, fmt.Sprint(ts.Runs),
			fmtShare(ts.FirstPassed, ts.Runs), fmtShare(ts.Passed, ts.Runs), fmt.Sprintf("%.2f", ts.Rates.Tries), passTry,
			fmt.Sprint(ts.Timeouts), fmt.Sprint(ts.TokenLimits)}
		treat := findTries(r.Tries, ts.Harness, r.Treatment)
		if ts.Arm == r.Treatment || treat == nil {
			row = append(row, "-", "-", "-", "-")
			t.add(row...)
			continue
		}
		d := ts.TreatmentDelta
		dPassTry := "-"
		if ts.Passed > 0 && treat.Passed > 0 {
			dPassTry = fmt.Sprintf("%+.2f", d.PassTry)
		}
		t.add(append(row, fmt.Sprintf("%+.0f%%", 100*d.FirstPass), fmt.Sprintf("%+.0f%%", 100*d.FinalPass), fmt.Sprintf("%+.2f", d.Tries), dPassTry)...)
	}
	s.addTable(t)
	if len(t.rows) > 0 {
		s.addLines("scored task runs, first and final are pass rates on the first try and after the last, pass try is the mean try of passing runs, d. columns are treatment minus arm, verdicts use final outcome scores")
	}
	return s
}

func triggerSection(r *Report) section {
	s := section{title: "Triggers"}
	recall := &table{caption: "positive cases, load recall", head: []string{"harness", "arm", "group", "runs", "first load", "any load"}, align: "lllrrr"}
	negative := &table{caption: "negative cases, false triggers", head: []string{"harness", "arm", "query", "runs", "false trigger"}, align: "lllrr"}
	confusion := &table{caption: "expected skills vs first loaded", head: []string{"harness", "arm", "expected", "loaded", "runs"}, align: "llllr"}
	var lines []string
	for _, tr := range r.Triggers {
		if tr.Recall.First.N > 0 {
			recall.add(tr.Harness, tr.Arm, "all", fmt.Sprint(tr.Recall.First.N), fmtRate(tr.Recall.First), fmtRate(tr.Recall.Any))
		}
		for _, rc := range tr.BySkill {
			recall.add(tr.Harness, tr.Arm, "skill "+rc.Key, fmt.Sprint(rc.First.N), fmtRate(rc.First), fmtRate(rc.Any))
		}
		for _, rc := range tr.ByQuery {
			recall.add(tr.Harness, tr.Arm, "query "+rc.Key, fmt.Sprint(rc.First.N), fmtRate(rc.First), fmtRate(rc.Any))
		}
		for _, f := range slices.Concat([]FalseTrigger{tr.FalseTrigger}, tr.FalseByQuery) {
			if f.N > 0 {
				negative.add(tr.Harness, tr.Arm, f.Key, fmt.Sprint(f.N), fmtRate(f.Rate))
			}
		}
		for _, c := range tr.Confusion {
			confusion.add(tr.Harness, tr.Arm, c.Expected, c.Loaded, fmt.Sprint(c.Count))
		}
		if tr.RepeatedCases > 0 {
			lines = append(lines, fmt.Sprintf("%s %s consistency %d/%d cases (%.0f%%) agree on the first loaded skill",
				tr.Harness, tr.Arm, tr.ConsistentCases, tr.RepeatedCases, 100*tr.Consistency))
		}
	}
	s.addLines(lines...)
	s.addTable(recall)
	s.addTable(negative)
	s.addTable(confusion)
	return s
}

func efficiencySection(r *Report) section {
	s := section{title: "Efficiency"}
	t := &table{
		head: []string{"harness", "arm", "runs", "tok.in", "tok.out", "cost", "secs", "s/try", "turns", "tools", "added", "removed",
			"d.tok.in", "d.tok.out", "d.cost", "d.secs", "d.s/try", "d.turns", "d.tools", "d.added", "d.removed"},
		align: "ll" + strings.Repeat("r", 19),
	}
	for _, e := range r.Efficiency {
		row := append([]string{e.Harness, e.Arm, fmt.Sprint(e.Runs)}, meansCells(e.Mean, false)...)
		if e.Arm == r.Treatment {
			row = append(row, slices.Repeat([]string{"-"}, 9)...)
		} else {
			row = append(row, meansCells(e.TreatmentExtra, true)...)
		}
		t.add(row...)
	}
	s.addTable(t)
	if len(t.rows) > 0 {
		s.addLines("means per scored run, s/try is seconds per try, added and removed count diff lines, d. columns are treatment minus arm, efficiency never enters a verdict")
	}
	return s
}

// meansCells formats m in efficiency column order, with a sign on every
// value when m is a difference.
func meansCells(m Means, delta bool) []string {
	sign, dollar := "", "$"
	if delta {
		sign, dollar = "+", ""
	}
	return []string{
		fmt.Sprintf("%"+sign+".0f", m.TokensIn), fmt.Sprintf("%"+sign+".0f", m.TokensOut),
		fmt.Sprintf("%s%"+sign+".4f", dollar, m.CostUSD),
		fmt.Sprintf("%"+sign+".1f", m.Seconds), fmt.Sprintf("%"+sign+".1f", m.SecondsPerTry),
		fmt.Sprintf("%"+sign+".1f", m.Turns), fmt.Sprintf("%"+sign+".1f", m.ToolCalls),
		fmt.Sprintf("%"+sign+".1f", m.LinesAdded), fmt.Sprintf("%"+sign+".1f", m.LinesRemoved),
	}
}

// fmtShare formats hits out of n with the percentage.
func fmtShare(hits, n int) string {
	return fmt.Sprintf("%d/%d %.0f%%", hits, n, 100*ratio(hits, n))
}

func dimensionSection(r *Report) section {
	s := section{title: "Dimensions"}
	known := []string{"outcome", "safety", "process", "trigger"}
	var keys []string
	for _, d := range r.Dimensions {
		for k := range d.Mean {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		ia, ib := slices.Index(known, a), slices.Index(known, b)
		if ia < 0 {
			ia = len(known)
		}
		if ib < 0 {
			ib = len(known)
		}
		return cmp.Or(cmp.Compare(ia, ib), cmp.Compare(a, b))
	})
	t := &table{head: append([]string{"harness", "arm"}, keys...), align: "ll" + strings.Repeat("r", len(keys))}
	for _, d := range r.Dimensions {
		row := []string{d.Harness, d.Arm}
		for _, k := range keys {
			if n := d.Counts[k]; n > 0 {
				row = append(row, fmt.Sprintf("%.2f", d.Mean[k]))
			} else {
				row = append(row, "-")
			}
		}
		t.add(row...)
	}
	s.addTable(t)
	return s
}

func fmtCI(iv stats.Interval) string { return fmt.Sprintf("[%+.3f, %+.3f]", iv.Lo, iv.Hi) }

func fmtRate(r Rate) string {
	if r.N == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d %.0f%% [%.0f-%.0f]", r.Hits, r.N, 100*r.Value, 100*r.CI.Lo, 100*r.CI.Hi)
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func mark(b bool, s string) string {
	if b {
		return s
	}
	return ""
}
