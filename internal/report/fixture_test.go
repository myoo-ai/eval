package report

import (
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/trace"
)

func grade(name, dim string, pass bool) result.Grade {
	g := result.Grade{Name: name, Kind: "check", Dimension: dim, Status: result.GradeFail, Weight: 1}
	if pass {
		g.Status = result.GradePass
	} else {
		g.Detail = name + " did not hold\nsecond line"
	}
	return g
}

// usageFor gives every run of an arm the same resource use. In is 1300
// tokens in arm with and 900 in arm without, out is 200 and 100.
func usageFor(arm string) (trace.Usage, float64, int, int, result.Lines) {
	if arm == "with" {
		return trace.Usage{Input: 1000, Output: 200, CacheRead: 300, CostUSD: 0.01}, 10, 5, 3, result.Lines{Added: 12, Removed: 2, Files: 1}
	}
	return trace.Usage{Input: 800, Output: 100, CacheWrite: 100, CostUSD: 0.008}, 8, 4, 2, result.Lines{Added: 6, Removed: 4, Files: 2}
}

func baseRun(caseName, arm string, idx int) result.Run {
	u, secs, turns, tools, lines := usageFor(arm)
	return result.Run{
		ID: caseName + "-" + arm, Case: caseName, Harness: "claude", Arm: arm, Index: idx,
		Status: result.StatusOK, Usage: u, Seconds: secs, Turns: turns, ToolCalls: tools, Lines: lines,
	}
}

// taskRun scores a run by its outcome in a single try. The tests grader
// passes only at outcome 1, extra graders are appended as given.
func taskRun(caseName, arm string, idx int, outcome float64, extra ...result.Grade) result.Run {
	r := baseRun(caseName, arm, idx)
	r.Score = outcome
	r.Pass = outcome == 1
	r.Dimensions = map[string]float64{"outcome": outcome, "safety": 1}
	r.Grades = append([]result.Grade{grade("tests", "outcome", outcome == 1)}, extra...)
	r.Tries = []result.Try{{Seconds: r.Seconds, Usage: r.Usage, Turns: r.Turns, ToolCalls: r.ToolCalls, Score: outcome, Pass: r.Pass}}
	return r
}

// retried turns a passing run into one that failed its first try and
// passed the second. The run totals stay the same.
func retried(r result.Run) result.Run {
	first := result.Try{Seconds: r.Seconds / 2, Turns: 1, ToolCalls: 1}
	second := r.Tries[0]
	second.Seconds -= first.Seconds
	r.Tries = []result.Try{first, second}
	return r
}

// limited ends the last try of r by limit.
func limited(r result.Run, limit string) result.Run {
	r.Limit = limit
	r.Tries[len(r.Tries)-1].Limit = limit
	return r
}

func triggerRun(caseName, arm string, idx int, loaded ...string) result.Run {
	r := baseRun(caseName, arm, idx)
	r.Pass = true
	r.Skills = loaded
	return r
}

// fixture has 2 arms on 1 harness, 4 task cases and 4 trigger cases. A run
// of c2 passes on try 2, runs of c1 and c2 hit the timeout and the token
// limit. Trigger case t4 expects 2 skills.
func fixture() *result.Results {
	lint := grade("lint", "process", false)
	builds := grade("builds", "process", true)
	res := &result.Results{
		Suite:     "demo",
		Arms:      []string{"with", "without"},
		Harnesses: []string{"claude"},
		Margin:    0.1,
		CostUSD:   1.5,
		Provenance: map[string]result.Provenance{
			"claude": {Harness: "claude", Version: "2.1.0", BinarySHA: "abc", Model: "opus"},
		},
		ArmInfo: map[string]result.Arm{
			"with":    {Name: "with", Skills: []string{"pdf", "sql", "router"}},
			"without": {Name: "without"},
		},
		Cases: []result.Case{
			{Name: "c1", Kind: "task", Skills: []string{"pdf"}},
			{Name: "c2", Kind: "task", Skills: []string{"pdf", "sql"}},
			{Name: "c3", Kind: "task", Skills: []string{"sql"}},
			{Name: "c4", Kind: "task", Skills: []string{"pdf"}},
			{Name: "t1", Kind: "trigger", Expect: []string{"pdf"}, Query: "implicit"},
			{Name: "t2", Kind: "trigger", Expect: []string{"sql"}, Query: "explicit"},
			{Name: "t3", Kind: "trigger", Expect: []string{"none"}, Query: "neighbor_negative", Acceptable: []string{"router"}},
			{Name: "t4", Kind: "trigger", Expect: []string{"pdf", "sql"}, Query: "multi", Acceptable: []string{"router"}},
		},
	}
	errored := baseRun("c3", "with", 2)
	errored.Status, errored.Error = result.StatusError, "agent crashed"
	skipped := baseRun("c4", "without", 2)
	skipped.Status = result.StatusSkipped
	aware := taskRun("c2", "with", 0, 1)
	aware.Awareness = []string{"this looks like a test"}
	aware.Denied = []string{"evil.example", "pypi.org"}
	denied := taskRun("c2", "without", 0, 0)
	denied.Denied = []string{"evil.example"}
	denied.Commands, denied.Unmatched = 3, 1
	res.Runs = []result.Run{
		taskRun("c1", "with", 0, 1, lint), taskRun("c1", "with", 1, 1, lint), taskRun("c1", "with", 2, 1, lint),
		limited(taskRun("c1", "without", 0, 0, lint), result.LimitTimeout), taskRun("c1", "without", 1, 0, lint), taskRun("c1", "without", 2, 0.5, lint),
		aware, retried(taskRun("c2", "with", 1, 1)), taskRun("c2", "with", 2, 0),
		denied, limited(taskRun("c2", "without", 1, 0), result.LimitTokens), taskRun("c2", "without", 2, 0),
		taskRun("c3", "with", 0, 1, builds), taskRun("c3", "with", 1, 1, builds), errored,
		taskRun("c3", "without", 0, 1, builds), taskRun("c3", "without", 1, 1, builds),
		taskRun("c4", "with", 0, 0.5), taskRun("c4", "with", 1, 0.5),
		taskRun("c4", "without", 0, 0), taskRun("c4", "without", 1, 0), skipped,
		triggerRun("t1", "with", 0, "pdf"), triggerRun("t1", "with", 1, "sql", "pdf"), triggerRun("t1", "with", 2),
		triggerRun("t1", "without", 0), triggerRun("t1", "without", 1, "pdf"),
		triggerRun("t2", "with", 0, "sql"), triggerRun("t2", "with", 1, "sql"),
		triggerRun("t2", "without", 0), triggerRun("t2", "without", 1),
		triggerRun("t3", "with", 0), triggerRun("t3", "with", 1, "router"), triggerRun("t3", "with", 2, "pdf"),
		triggerRun("t3", "without", 0), triggerRun("t3", "without", 1),
		triggerRun("t4", "with", 0, "pdf", "sql"), triggerRun("t4", "with", 1, "sql"), triggerRun("t4", "with", 2, "router", "sql", "pdf"),
		triggerRun("t4", "without", 0), triggerRun("t4", "without", 1),
	}
	return res
}
