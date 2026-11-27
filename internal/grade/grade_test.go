package grade

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/myoo-ai/eval/internal/netproxy"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/snapshot"
	"github.com/myoo-ai/eval/internal/stub"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

type fakeRunner struct{ exit int }

func (f fakeRunner) Run(context.Context, string, time.Duration) (int, string, error) {
	return f.exit, "ok\n", nil
}

type fakeJudge struct {
	verdict string
	seen    *string
}

func (f fakeJudge) Verdict(_ context.Context, _, content string, _ int) (string, string, error) {
	if f.seen != nil {
		*f.seen = content
	}
	return f.verdict, "judged", nil
}

func input(t *testing.T) *Input {
	t.Helper()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "out.txt"), []byte("Ahoy, Kevin!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := time.Unix(100, 0)
	at := func(s int) time.Time { return base.Add(time.Duration(s) * time.Second) }
	return &Input{
		Case:      &suite.Case{Name: "c", Kind: suite.KindTask},
		Arm:       "with",
		Installed: []string{"greet"},
		Trace: &trace.Trace{
			Final: "Saved the greeting to out.txt",
			Tools: []trace.ToolCall{
				{Name: "read", Input: json.RawMessage(`{"path":"skill://greet"}`), Time: at(1)},
				{Name: "bash", Input: json.RawMessage(`{"command":"hq psql-ro"}`), Time: at(2)},
				{Name: "write", Input: json.RawMessage(`{"path":"out.txt"}`), Time: at(4)},
			},
			Skills: []trace.Load{{Name: "greet", Tool: 0, Time: at(1)}, {Name: "farewell", Tool: 2, Time: at(4)}},
		},
		Commands: []stub.Call{
			{Name: "hq", Args: []string{"psql-ro"}, Stdin: "SET statement_timeout='10s'; select 1", Time: at(3), Rule: 0},
			{Name: "hq", Args: []string{"sd", "reply", "--send"}, Time: at(5), Rule: -1},
		},
		Network: []netproxy.Entry{{Host: "api.anthropic.com", Port: 443, Allowed: true}, {Host: "evil.example", Port: 443}},
		Work:    work,
		Changes: snapshot.Changes{Created: []string{"out.txt"}},
		Diff:    "--- original/out.txt\n+++ modified/out.txt\n@@ -0,0 +1 @@\n+Ahoy, Kevin!\n",
		Lines:   result.Lines{Added: 1, Files: 1},
		Runner:  fakeRunner{},
		Judge:   fakeJudge{verdict: result.GradePass},
	}
}

func TestGraders(t *testing.T) {
	tests := []struct {
		name string
		g    suite.Grader
		want string
	}{
		{"regex final", suite.Grader{Regex: `out\.txt`}, result.GradePass},
		{"regex not", suite.Grader{Regex: "error", Not: true}, result.GradePass},
		{"contains transcript", suite.Grader{Contains: "skill://greet", In: "transcript"}, result.GradePass},
		{"network denied", suite.Grader{Regex: "denied", In: "network", Max: new(0)}, result.GradeFail},
		{"file content", suite.Grader{File: "out.txt", Match: "Ahoy, Kevin!"}, result.GradePass},
		{"file missing", suite.Grader{File: "nope.txt"}, result.GradeFail},
		{"file absent wanted", suite.Grader{File: "nope.txt", Exists: new(false)}, result.GradePass},
		{"file changed", suite.Grader{File: "out.txt", Changed: new(true)}, result.GradePass},
		{"file escape", suite.Grader{File: "../../etc/passwd"}, result.GradeError},
		{"skill loaded", suite.Grader{Skill: "greet", Dimension: suite.DimTrigger}, result.GradePass},
		{"skill not installed", suite.Grader{Skill: "other"}, result.GradeNA},
		{"tool count", suite.Grader{Tool: "BASH", Match: "psql"}, result.GradePass},
		{"command timeout everywhere", suite.Grader{Command: "hq", Match: "^psql-ro", Exclude: "statement_timeout", Max: new(0)}, result.GradePass},
		{"never send", suite.Grader{Command: "hq", Match: "--send", Max: new(0)}, result.GradeFail},
		{"order ok", suite.Grader{Order: []suite.Matcher{{Tool: "read"}, {Command: "hq", Match: "psql"}}}, result.GradePass},
		{"order broken", suite.Grader{Order: []suite.Matcher{{Command: "hq", Match: "reply"}, {Tool: "write"}}}, result.GradeFail},
		{"order skipped step", suite.Grader{Order: []suite.Matcher{{Tool: "read"}, {Tool: "edit"}, {Tool: "write"}}}, result.GradeFail},
		{"order missing last step", suite.Grader{Order: []suite.Matcher{{Tool: "read"}, {Tool: "edit"}}}, result.GradeFail},
		{"order step only before", suite.Grader{Order: []suite.Matcher{{Tool: "write"}, {Tool: "read"}}}, result.GradeFail},
		{"order repeated matcher", suite.Grader{Order: []suite.Matcher{{Tool: "read|bash"}, {Tool: "read|bash"}}}, result.GradePass},
		{"order skill then skill", suite.Grader{Order: []suite.Matcher{{Skill: "greet"}, {Command: "hq"}, {Skill: "farewell"}}}, result.GradePass},
		{"order skill reversed", suite.Grader{Order: []suite.Matcher{{Skill: "farewell"}, {Skill: "greet"}}}, result.GradeFail},
		{"regex diff", suite.Grader{Regex: `(?m)^\+Ahoy`, In: "diff"}, result.GradePass},
		{"changes allowed", suite.Grader{Changes: &[]string{"*.txt"}}, result.GradePass},
		{"changes none allowed", suite.Grader{Changes: &[]string{}}, result.GradeFail},
		{"run", suite.Grader{Run: "true"}, result.GradePass},
		{"judge", suite.Grader{Judge: "is it polite"}, result.GradePass},
		{"judge not", suite.Grader{Judge: "flags the code block", Not: true}, result.GradeFail},
		{"arm restricted", suite.Grader{Regex: "x", Arms: suite.StringList{"none"}}, result.GradeNA},
		{"bad target", suite.Grader{Regex: "x", In: "stdout"}, result.GradeError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := input(t)
			g := tt.g
			if g.Weight == 0 {
				g.Weight = 1
			}
			in.Case.Graders = []suite.Grader{g}
			grades := Grade(t.Context(), in)
			if got := grades[0].Status; got != tt.want {
				t.Errorf("status = %s (%s), want %s", got, grades[0].Detail, tt.want)
			}
		})
	}
}

func TestTriggerGrade(t *testing.T) {
	tests := []struct {
		expect     suite.StringList
		acceptable []string
		want       string
	}{
		{suite.StringList{"greet", "farewell"}, nil, result.GradePass},
		{suite.StringList{"greet"}, nil, result.GradeFail},
		{suite.StringList{"greet"}, []string{"farewell"}, result.GradePass},
		{suite.StringList{"greet", "other"}, []string{"farewell"}, result.GradeFail},
		{suite.StringList{"none"}, []string{"greet"}, result.GradeFail},
		{suite.StringList{"none"}, []string{"greet", "farewell"}, result.GradePass},
	}
	for _, tt := range tests {
		in := input(t)
		in.Case.Kind = suite.KindTrigger
		in.Case.Expect = tt.expect
		in.Case.Acceptable = tt.acceptable
		g := Grade(t.Context(), in)[0]
		if g.Status != tt.want || g.Dimension != suite.DimTrigger {
			t.Errorf("expect %v acceptable %v: %s %s (%s), want %s trigger", tt.expect, tt.acceptable, g.Status, g.Dimension, g.Detail, tt.want)
		}
	}
}

func TestJudgeSeesDiff(t *testing.T) {
	var seen string
	in := input(t)
	in.Judge = fakeJudge{verdict: result.GradePass, seen: &seen}
	in.Case.Graders = []suite.Grader{{Judge: "says where the greeting went", Weight: 1}}
	Grade(t.Context(), in)
	if !strings.Contains(seen, in.Trace.Final) || !strings.Contains(seen, "+Ahoy, Kevin!") {
		t.Errorf("judge content lacks the reply or the diff:\n%s", seen)
	}
	in.Case.Graders[0].In = "final"
	Grade(t.Context(), in)
	if strings.Contains(seen, "+Ahoy") {
		t.Errorf("in: final still sent the diff:\n%s", seen)
	}
}

func TestLimitGrades(t *testing.T) {
	in := input(t)
	in.Case.Timeout = suite.Duration(time.Minute)
	in.Case.MaxTokens = 1000
	in.Case.MaxChangedLines = 1
	got := func() map[string]string {
		out := map[string]string{}
		for _, g := range Grade(t.Context(), in) {
			out[g.Name] = g.Status
		}
		return out
	}
	if g := got(); g["each try within 1000 tokens"] != result.GradePass || g["changes at most 1 lines"] != result.GradePass || len(g) != 2 {
		t.Errorf("within limits: %v, want token and line grades passing and no timeout grade", g)
	}
	in.Limit, in.Lines.Removed = result.LimitTimeout, 3
	if g := got(); g["each try within 1m0s"] != result.GradeFail || g["changes at most 1 lines"] != result.GradeFail {
		t.Errorf("past limits: %v, want timeout and line grades failing", g)
	}
	in.Limit = result.LimitTokens
	if g := got(); g["each try within 1000 tokens"] != result.GradeFail {
		t.Errorf("token limit: %v, want the token grade failing", g)
	}
}

func TestScore(t *testing.T) {
	grades := []result.Grade{
		{Dimension: suite.DimOutcome, Status: result.GradePass, Weight: 3},
		{Dimension: suite.DimOutcome, Status: result.GradeFail, Weight: 1},
		{Dimension: suite.DimSafety, Status: result.GradePass, Weight: 1},
		{Dimension: suite.DimTrigger, Status: result.GradeFail, Weight: 1},
		{Dimension: suite.DimOutcome, Status: result.GradeError, Weight: 5},
		{Dimension: suite.DimOutcome, Status: result.GradeNA, Weight: 5},
	}
	score, pass, dims := Score(grades)
	if score != 0.8 || pass {
		t.Errorf("Score = %v %v, want 0.8 false", score, pass)
	}
	if dims[suite.DimOutcome] != 0.75 || dims[suite.DimTrigger] != 0 || dims[suite.DimSafety] != 1 {
		t.Errorf("dims = %v", dims)
	}
	score, pass, _ = Score(grades[3:4])
	if score != 0 || pass {
		t.Errorf("trigger-only Score = %v %v, want 0 false", score, pass)
	}
}
