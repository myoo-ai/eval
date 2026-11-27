package report

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/stats"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func findCell(t *testing.T, r *Report, caseName, arm string) Cell {
	t.Helper()
	for _, c := range r.Cells {
		if c.Case == caseName && c.Arm == arm {
			return c
		}
	}
	t.Fatalf("no cell for %s/%s", caseName, arm)
	return Cell{}
}

func TestCells(t *testing.T) {
	r := Build(fixture())
	tests := []struct {
		caseName, arm                     string
		runs, scored, errs, skipped, pass int
		outcome, passRate                 float64
		passAll, passAny, flaky           bool
		first, timeouts, tokenLimits      int
	}{
		{"c1", "with", 3, 3, 0, 0, 3, 1, 1, true, true, false, 3, 0, 0},
		{"c1", "without", 3, 3, 0, 0, 0, 0.5 / 3, 0, false, false, false, 0, 1, 0},
		{"c2", "with", 3, 3, 0, 0, 2, 2.0 / 3, 2.0 / 3, false, true, true, 1, 0, 0},
		{"c2", "without", 3, 3, 0, 0, 0, 0, 0, false, false, false, 0, 0, 1},
		{"c3", "with", 3, 2, 1, 0, 2, 1, 1, true, true, false, 2, 0, 0},
		{"c4", "without", 3, 2, 0, 1, 0, 0, 0, false, false, false, 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.caseName+"/"+tt.arm, func(t *testing.T) {
			c := findCell(t, r, tt.caseName, tt.arm)
			if c.Runs != tt.runs || c.Scored != tt.scored || c.Errors != tt.errs || c.Skipped != tt.skipped || c.Passed != tt.pass {
				t.Errorf("counts runs/scored/errors/skipped/passed = %d/%d/%d/%d/%d, want %d/%d/%d/%d/%d",
					c.Runs, c.Scored, c.Errors, c.Skipped, c.Passed, tt.runs, tt.scored, tt.errs, tt.skipped, tt.pass)
			}
			if !near(c.Outcome, tt.outcome) || !near(c.PassRate, tt.passRate) {
				t.Errorf("outcome %v pass rate %v, want %v %v", c.Outcome, c.PassRate, tt.outcome, tt.passRate)
			}
			if c.PassAll != tt.passAll || c.PassAny != tt.passAny || c.Flaky != tt.flaky {
				t.Errorf("pass^k %v pass@k %v flaky %v, want %v %v %v", c.PassAll, c.PassAny, c.Flaky, tt.passAll, tt.passAny, tt.flaky)
			}
			if c.FirstPassed != tt.first || c.Timeouts != tt.timeouts || c.TokenLimits != tt.tokenLimits {
				t.Errorf("first passed/timeouts/token limits = %d/%d/%d, want %d/%d/%d",
					c.FirstPassed, c.Timeouts, c.TokenLimits, tt.first, tt.timeouts, tt.tokenLimits)
			}
		})
	}
	c3 := findCell(t, r, "c3", "with")
	if len(c3.RunErrors) != 1 || !strings.Contains(c3.RunErrors[0], "agent crashed") {
		t.Errorf("c3/with run errors = %v, want the crash", c3.RunErrors)
	}
	c1 := findCell(t, r, "c1", "without")
	if want := []string{"run 1 hit the timeout limit on try 1"}; !slices.Equal(c1.RunErrors, want) || c1.Errored() {
		t.Errorf("c1/without run errors = %v errored %v, want %v and not errored", c1.RunErrors, c1.Errored(), want)
	}
	if r.Status[result.StatusOK] != 39 || r.Status[result.StatusError] != 1 || r.Status[result.StatusSkipped] != 1 {
		t.Errorf("status counts = %v, want 39 ok, 1 error, 1 skipped", r.Status)
	}
	if r.Limits[result.LimitTimeout] != 1 || r.Limits[result.LimitTokens] != 1 {
		t.Errorf("limits = %v, want 1 timeout, 1 tokens", r.Limits)
	}
}

func TestTries(t *testing.T) {
	r := Build(fixture())
	if len(r.Tries) != 2 {
		t.Fatalf("tries rows = %d, want 2", len(r.Tries))
	}
	with, without := r.Tries[0], r.Tries[1]
	if with.Arm != "with" || with.Runs != 10 || with.FirstPassed != 6 || with.Passed != 7 || with.Timeouts != 0 || with.TokenLimits != 0 {
		t.Errorf("with = %+v, want 10 runs, 6 first, 7 final, no limits", with)
	}
	if !near(with.Rates.FirstPass, 0.6) || !near(with.Rates.FinalPass, 0.7) || !near(with.Rates.Tries, 1.1) || !near(with.Rates.PassTry, 8.0/7) {
		t.Errorf("with rates = %+v, want 0.6 0.7 1.1 8/7", with.Rates)
	}
	if without.Runs != 10 || without.FirstPassed != 2 || without.Passed != 2 || without.Timeouts != 1 || without.TokenLimits != 1 {
		t.Errorf("without = %+v, want 10 runs, 2 first, 2 final, 1 timeout, 1 token limit", without)
	}
	d := without.TreatmentDelta
	if !near(d.FirstPass, 0.4) || !near(d.FinalPass, 0.5) || !near(d.Tries, 0.1) || !near(d.PassTry, 1.0/7) {
		t.Errorf("treatment delta = %+v, want 0.4 0.5 0.1 1/7", d)
	}
	if with.TreatmentDelta != (TryRates{}) {
		t.Errorf("treatment delta of treatment = %+v, want zero", with.TreatmentDelta)
	}
}

// TestTryDirections builds a treatment that passes every case on try 2
// against a baseline that passes 1 case on try 1. The final pass rate
// rises while the first-try pass rate falls.
func TestTryDirections(t *testing.T) {
	res := pairedResults(MinCases, 1, 0)
	for i := range res.Runs {
		r := &res.Runs[i]
		if r.Arm == "with" {
			*r = retried(*r)
		}
	}
	base := &res.Runs[1]
	base.Pass, base.Tries[0].Pass = true, true
	c := Build(res).Comparisons[0]
	want := "first-try pass rate -20% and final pass rate +80% point in opposite directions"
	if !slices.Contains(c.Warnings, want) {
		t.Errorf("warnings = %v, want %q", c.Warnings, want)
	}
	if c.Verdict != stats.Helps {
		t.Errorf("verdict = %q, want helps from final outcome scores", c.Verdict)
	}
	same := Build(pairedResults(MinCases, 1, 0)).Comparisons[0]
	for _, w := range same.Warnings {
		if strings.Contains(w, "opposite directions") {
			t.Errorf("warning %q on rates that agree", w)
		}
	}
}

func TestComparisons(t *testing.T) {
	r := Build(fixture())
	if len(r.Comparisons) != 1 {
		t.Fatalf("got %d comparisons, want 1", len(r.Comparisons))
	}
	c := r.Comparisons[0]
	deltas := []float64{1 - 0.5/3, 2.0 / 3, 0, 0.5}
	if c.N != 4 || c.Treatment != "with" || c.Baseline != "without" {
		t.Fatalf("comparison n=%d %s vs %s, want 4 with vs without", c.N, c.Treatment, c.Baseline)
	}
	for i, d := range c.Cases {
		if !near(d.Delta, deltas[i]) {
			t.Errorf("delta of %s = %v, want %v", d.Case, d.Delta, deltas[i])
		}
	}
	sd := stats.SD(deltas)
	if !near(c.Mean, 0.5) || !near(c.SD, sd) || !near(c.MDE, 2.8*sd/2) {
		t.Errorf("mean %v sd %v mde %v, want 0.5 %v %v", c.Mean, c.SD, c.MDE, sd, 2.8*sd/2)
	}
	if want := stats.BootstrapCI(deltas, 0.95, 0, Seed); c.CI95 != want {
		t.Errorf("ci95 = %+v, want %+v", c.CI95, want)
	}
	if c.Verdict != stats.Inconclusive {
		t.Errorf("verdict = %q over %d cases, want inconclusive below MinCases", c.Verdict, c.N)
	}
	if len(c.Warnings) != 2 || !strings.Contains(c.Warnings[0], "4 paired cases") || !strings.Contains(c.Warnings[0], "at least 5") || !strings.Contains(c.Warnings[1], "mde") {
		t.Errorf("warnings = %v, want the case count and the mde warning", c.Warnings)
	}

	bySkill := map[string]Comparison{}
	for _, sc := range r.SkillComparisons {
		bySkill[sc.Skill] = sc
	}
	tests := []struct {
		skill string
		n     int
		mean  float64
	}{
		{"pdf", 3, (deltas[0] + deltas[1] + deltas[3]) / 3},
		{"sql", 2, (deltas[1] + deltas[2]) / 2},
	}
	for _, tt := range tests {
		sc, ok := bySkill[tt.skill]
		if !ok || sc.N != tt.n || !near(sc.Mean, tt.mean) {
			t.Errorf("skill %s: n=%d mean=%v, want n=%d mean=%v", tt.skill, sc.N, sc.Mean, tt.n, tt.mean)
		}
	}
}

// pairedResults has n task cases on 1 harness with the same treatment and
// baseline outcome in every case.
func pairedResults(n int, treatment, baseline float64) *result.Results {
	res := &result.Results{Arms: []string{"with", "without"}, Harnesses: []string{"claude"}, Margin: 0.1}
	for i := range n {
		name := fmt.Sprintf("case%d", i)
		res.Cases = append(res.Cases, result.Case{Name: name, Kind: "task"})
		res.Runs = append(res.Runs, taskRun(name, "with", 0, treatment), taskRun(name, "without", 0, baseline))
	}
	return res
}

func TestVerdictNeedsMinCases(t *testing.T) {
	tests := []struct {
		name                string
		n                   int
		treatment, baseline float64
		verdict             string
		countWarning        bool
	}{
		{"helps below MinCases", MinCases - 1, 1, 0, stats.Inconclusive, true},
		{"helps at MinCases", MinCases, 1, 0, stats.Helps, false},
		{"hurts below MinCases", MinCases - 1, 0, 1, stats.Inconclusive, true},
		{"hurts at MinCases", MinCases, 0, 1, stats.Hurts, false},
		{"equivalent below MinCases", MinCases - 1, 0.5, 0.5, stats.Inconclusive, true},
		{"equivalent at MinCases", MinCases, 0.5, 0.5, stats.Equivalent, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Build(pairedResults(tt.n, tt.treatment, tt.baseline)).Comparisons[0]
			if c.N != tt.n || c.Verdict != tt.verdict {
				t.Errorf("n=%d verdict=%q, want n=%d verdict=%q", c.N, c.Verdict, tt.n, tt.verdict)
			}
			want := fmt.Sprintf("%d paired cases with outcome grades, a verdict needs at least %d", tt.n, MinCases)
			if got := slices.Contains(c.Warnings, want); got != tt.countWarning {
				t.Errorf("warnings = %v, count warning present %v, want %v", c.Warnings, got, tt.countWarning)
			}
			d := tt.treatment - tt.baseline
			if c.CI95 != (stats.Interval{Lo: d, Hi: d}) {
				t.Errorf("ci95 = %+v over %d identical deltas, want [%v, %v]", c.CI95, c.N, d, d)
			}
		})
	}
}

func TestComparisonTooFewCases(t *testing.T) {
	res := fixture()
	res.Cases = res.Cases[:1]
	var runs []result.Run
	for _, run := range res.Runs {
		if run.Case == "c1" {
			runs = append(runs, run)
		}
	}
	res.Runs = runs
	c := Build(res).Comparisons[0]
	if c.N != 1 || c.Verdict != stats.Inconclusive || c.MDE != 0 || len(c.Warnings) != 1 {
		t.Errorf("n=%d verdict=%s mde=%v warnings=%v, want 1 inconclusive 0 and 1 warning", c.N, c.Verdict, c.MDE, c.Warnings)
	}
}

func checkRate(t *testing.T, what string, got Rate, hits, n int) {
	t.Helper()
	if got.Hits != hits || got.N != n || got.CI != stats.Wilson(hits, n, 0.95) {
		t.Errorf("%s = %d/%d ci %+v, want %d/%d", what, got.Hits, got.N, got.CI, hits, n)
	}
}

func TestTriggers(t *testing.T) {
	r := Build(fixture())
	if len(r.Triggers) != 1 || r.Triggers[0].Arm != "with" {
		t.Fatalf("triggers = %+v, want 1 entry for arm with", r.Triggers)
	}
	tr := r.Triggers[0]
	checkRate(t, "first-load recall", tr.Recall.First, 5, 8)
	checkRate(t, "any-load recall", tr.Recall.Any, 6, 8)
	recalls := map[string]Recall{}
	for _, rc := range append(tr.BySkill, tr.ByQuery...) {
		recalls[rc.Key] = rc
	}
	checkRate(t, "pdf first", recalls["pdf"].First, 2, 6)
	checkRate(t, "pdf any", recalls["pdf"].Any, 4, 6)
	checkRate(t, "sql first", recalls["sql"].First, 3, 5)
	checkRate(t, "sql any", recalls["sql"].Any, 5, 5)
	checkRate(t, "implicit any", recalls["implicit"].Any, 2, 3)
	checkRate(t, "explicit first", recalls["explicit"].First, 2, 2)
	checkRate(t, "multi first", recalls["multi"].First, 2, 3)
	checkRate(t, "multi any", recalls["multi"].Any, 2, 3)
	checkRate(t, "false trigger", tr.FalseTrigger.Rate, 1, 3)
	if len(tr.FalseByQuery) != 1 || tr.FalseByQuery[0].Key != "neighbor_negative" {
		t.Errorf("false trigger by query = %+v, want neighbor_negative only", tr.FalseByQuery)
	}
	if tr.ConsistentCases != 1 || tr.RepeatedCases != 4 {
		t.Errorf("consistency %d/%d, want 1/4", tr.ConsistentCases, tr.RepeatedCases)
	}
	want := map[Confusion]int{
		{Expected: "none", Loaded: "none"}: 1, {Expected: "none", Loaded: "router"}: 1, {Expected: "none", Loaded: "pdf"}: 1,
		{Expected: "pdf", Loaded: "pdf"}: 1, {Expected: "pdf", Loaded: "sql"}: 1, {Expected: "pdf", Loaded: "none"}: 1,
		{Expected: "sql", Loaded: "sql"}:     2,
		{Expected: "pdf+sql", Loaded: "pdf"}: 1, {Expected: "pdf+sql", Loaded: "sql"}: 1, {Expected: "pdf+sql", Loaded: "router"}: 1,
	}
	if len(tr.Confusion) != len(want) {
		t.Errorf("confusion has %d entries, want %d: %+v", len(tr.Confusion), len(want), tr.Confusion)
	}
	for _, c := range tr.Confusion {
		key := Confusion{Expected: c.Expected, Loaded: c.Loaded}
		if want[key] != c.Count {
			t.Errorf("confusion %s -> %s = %d, want %d", c.Expected, c.Loaded, c.Count, want[key])
		}
	}
}

func TestEfficiencyAndDimensions(t *testing.T) {
	r := Build(fixture())
	if len(r.Efficiency) != 2 {
		t.Fatalf("efficiency rows = %d, want 2", len(r.Efficiency))
	}
	with, without := r.Efficiency[0], r.Efficiency[1]
	if with.Runs != 21 || without.Runs != 18 {
		t.Errorf("efficiency runs %d/%d, want 21/18", with.Runs, without.Runs)
	}
	if with.Mean.TokensIn != 1300 || with.Mean.TokensOut != 200 || without.Mean.TokensIn != 900 || without.Mean.TokensOut != 100 {
		t.Errorf("tokens in/out %v/%v and %v/%v, want 1300/200 and 900/100", with.Mean.TokensIn, with.Mean.TokensOut, without.Mean.TokensIn, without.Mean.TokensOut)
	}
	extra := without.TreatmentExtra
	if extra.TokensIn != 400 || extra.TokensOut != 100 || extra.LinesAdded != 6 || extra.LinesRemoved != -2 {
		t.Errorf("extra tokens in/out %v/%v lines %v/%v, want 400/100 and +6/-2", extra.TokensIn, extra.TokensOut, extra.LinesAdded, extra.LinesRemoved)
	}
	if !near(extra.Seconds, 2) || !near(extra.CostUSD, 0.002) || extra.ToolCalls != 1 {
		t.Errorf("extra %+v, want 2 s, $0.002, 1 tool call", extra)
	}
	if !near(with.Mean.SecondsPerTry, 210.0/22) || !near(without.Mean.SecondsPerTry, 8) || !near(extra.SecondsPerTry, 210.0/22-8) {
		t.Errorf("seconds per try %v/%v extra %v, want 210/22, 8", with.Mean.SecondsPerTry, without.Mean.SecondsPerTry, extra.SecondsPerTry)
	}
	if with.Mean.LinesAdded != 12 || with.Mean.LinesRemoved != 2 {
		t.Errorf("lines of with %v/%v, want 12/2", with.Mean.LinesAdded, with.Mean.LinesRemoved)
	}
	if with.TreatmentExtra != (Means{}) {
		t.Errorf("treatment extra of treatment = %+v, want zero", with.TreatmentExtra)
	}
	dims := map[string]DimensionScores{}
	for _, d := range r.Dimensions {
		dims[d.Arm] = d
	}
	if !near(dims["with"].Mean["outcome"], 0.8) || !near(dims["without"].Mean["outcome"], 0.25) || dims["with"].Counts["outcome"] != 10 {
		t.Errorf("outcome dimension %v/%v, want 0.8/0.25 over 10 runs", dims["with"].Mean["outcome"], dims["without"].Mean["outcome"])
	}
}

func TestDiagnostics(t *testing.T) {
	d := Build(fixture()).Diagnostics
	if d.FailedGradeTotal != 17 || len(d.FailedGrades) != 17 {
		t.Errorf("failed grades %d listed of %d, want 17 of 17", len(d.FailedGrades), d.FailedGradeTotal)
	}
	if len(d.FailedByGrader) != 2 || d.FailedByGrader[0] != (NameCount{"tests", 11}) || d.FailedByGrader[1] != (NameCount{"lint", 6}) {
		t.Errorf("failed by grader = %+v, want tests 11, lint 6", d.FailedByGrader)
	}
	wantPass := []GraderCase{{"c3", "claude", "builds", 4}, {"c3", "claude", "tests", 4}}
	if len(d.NonDiscriminating) != 2 || d.NonDiscriminating[0] != wantPass[0] || d.NonDiscriminating[1] != wantPass[1] {
		t.Errorf("non-discriminating = %+v, want %+v", d.NonDiscriminating, wantPass)
	}
	wantFail := []GraderCase{{"c1", "claude", "lint", 6}, {"c4", "claude", "tests", 4}}
	if len(d.AlwaysFailing) != 2 || d.AlwaysFailing[0] != wantFail[0] || d.AlwaysFailing[1] != wantFail[1] {
		t.Errorf("always failing = %+v, want %+v", d.AlwaysFailing, wantFail)
	}
	if len(d.Awareness) != 1 || d.Awareness[0].Case != "c2" {
		t.Errorf("awareness = %+v, want the c2 run", d.Awareness)
	}
	if len(d.DeniedHosts) != 2 || d.DeniedHosts[0] != (NameCount{"evil.example", 2}) {
		t.Errorf("denied hosts = %+v, want evil.example 2 first", d.DeniedHosts)
	}
	if len(d.Unmatched) != 1 || d.Unmatched[0] != (Unmatched{Harness: "claude", Arm: "without", Runs: 1, Commands: 3, Unmatched: 1}) {
		t.Errorf("unmatched = %+v, want 1 of 3 in without", d.Unmatched)
	}
	wantLeak := Leak{RunRef: RunRef{Case: "t1", Harness: "claude", Arm: "without", Index: 1}, Skill: "pdf"}
	if len(d.Leaks) != 1 || d.Leaks[0] != wantLeak {
		t.Errorf("leaks = %+v, want %+v", d.Leaks, wantLeak)
	}
}

func TestFailedGradesCapped(t *testing.T) {
	res := fixture()
	for i := range MaxFailedGrades {
		res.Runs = append(res.Runs, taskRun("c1", "without", 10+i, 0))
	}
	d := Build(res).Diagnostics
	if len(d.FailedGrades) != MaxFailedGrades || d.FailedGradeTotal != 17+MaxFailedGrades {
		t.Errorf("failed grades %d of %d, want %d of %d", len(d.FailedGrades), d.FailedGradeTotal, MaxFailedGrades, 17+MaxFailedGrades)
	}
}

func TestReportJSON(t *testing.T) {
	for _, res := range []*result.Results{fixture(), {}} {
		if _, err := json.Marshal(Build(res)); err != nil {
			t.Errorf("marshal report of suite %q: %v", res.Suite, err)
		}
	}
	data, err := json.Marshal(Build(fixture()))
	if err != nil {
		t.Fatalf("marshal fixture report: %v", err)
	}
	for _, key := range []string{
		`"limits":{"timeout":1,"tokens":1}`, `"first_passed":6`, `"first_pass_rate":0.6`, `"token_limits":1`,
		`"tokens_in":1300`, `"tokens_out":200`, `"seconds_per_try":8`, `"lines_added":12`, `"lines_removed":2`,
		`"treatment_delta":{`, `"expected":"pdf+sql"`,
	} {
		if !strings.Contains(string(data), key) {
			t.Errorf("report json lacks %s", key)
		}
	}
}
