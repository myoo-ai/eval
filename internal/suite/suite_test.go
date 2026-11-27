package suite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "evals", "eval.yml"), "install:\n  skills: [../skills]\nruns: 4\nmax_tokens: 9000\nstubs:\n  hq:\n    - stdout_file: fixtures/out.txt\n")
	write(t, filepath.Join(dir, "evals", "fixtures", "out.txt"), "rows\n")
	write(t, filepath.Join(dir, "evals", "a", "case.yml"), "prompt: do it\ntimeout: 90\ntries: 2\ngraders:\n  - regex: done\n  - skill: prose\n")
	write(t, filepath.Join(dir, "evals", "a", "case.yaml"), "prompt: shadowed\n")
	write(t, filepath.Join(dir, "evals", "a", "eval", "nested", "case.yml"), "prompt: a fixture\n")
	write(t, filepath.Join(dir, "evals", "b", "case.yaml"), "kind: trigger\nexpect: [prose, ticket]\nruns: 2\n")
	write(t, filepath.Join(dir, "evals", "b", "prompt.md"), "write a blog post\n")
	write(t, filepath.Join(dir, "evals", "b", "workspace", "case.yml"), "not: a case\n")

	file, err := Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != filepath.Base(dir) {
		t.Errorf("name = %q, want %q", s.Name, filepath.Base(dir))
	}
	if len(s.Cases) != 2 {
		t.Fatalf("cases = %d, want 2 (shadowed, workspace and eval files are not cases)", len(s.Cases))
	}
	a, b := s.Cases[0], s.Cases[1]
	if a.Name != "a" || a.Runs != 4 || time.Duration(a.Timeout) != 90*time.Second || a.Prompt != "do it" {
		t.Errorf("case a = %s runs %d timeout %v prompt %q, want a 4 90s from case.yml", a.Name, a.Runs, time.Duration(a.Timeout), a.Prompt)
	}
	if a.Tries != 2 || a.MaxTokens != 9000 || a.RetryPrompt != DefaultRetryPrompt {
		t.Errorf("case a limits = %+v, want tries 2, max_tokens from the suite, default retry prompt", a.Limits)
	}
	if a.Graders[1].Dimension != DimTrigger || a.Graders[0].Dimension != DimOutcome {
		t.Errorf("dimensions = %s, %s, want outcome, trigger", a.Graders[0].Dimension, a.Graders[1].Dimension)
	}
	if b.Prompt != "write a blog post\n" || b.Window != DefaultWindow || b.Runs != 2 || b.Tries != 1 || len(b.Expect) != 2 {
		t.Errorf("case b prompt %q window %d runs %d tries %d expect %v", b.Prompt, b.Window, b.Runs, b.Tries, b.Expect)
	}
	if got := s.Stubs["hq"][0].StdoutFile; got != filepath.Join(s.Dir, "fixtures", "out.txt") {
		t.Errorf("stdout_file = %s, want it resolved against the suite", got)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "eval.yml"), "rnus: 3\n")
	_, err := Load(filepath.Join(dir, "eval.yml"))
	if err == nil || !strings.Contains(err.Error(), "rnus") {
		t.Fatalf("Load = %v, want an error naming the unknown key", err)
	}
}

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		pattern, name string
		want          bool
	}{
		{"**/case.yaml", "case.yaml", true},
		{"**/case.yaml", "a/b/case.yaml", true},
		{"*/case.yaml", "a/b/case.yaml", false},
		{"skills/*/evals/**", "skills/x/evals/y/case.yaml", true},
		{"**/evals", "skills/prose/evals", true},
		{"**/evals", "skills/prose/evals/file", false},
		{"prose-*", "prose-advisory", true},
	}
	for _, tt := range tests {
		if got := MatchGlob(tt.pattern, tt.name); got != tt.want {
			t.Errorf("MatchGlob(%q, %q) = %t, want %t", tt.pattern, tt.name, got, tt.want)
		}
	}
}

func TestGraderBoundsAndKind(t *testing.T) {
	zero, two := 0, 2
	tests := []struct {
		name     string
		g        Grader
		lo, hi   int
		negative bool
	}{
		{"default", Grader{Regex: "x"}, 1, -1, false},
		{"not", Grader{Regex: "x", Not: true}, 0, 0, true},
		{"max only", Grader{Command: "hq", Max: &zero}, 0, 0, true},
		{"min and max", Grader{Tool: "bash", Min: &two, Max: &two}, 2, 2, false},
	}
	for _, tt := range tests {
		lo, hi := tt.g.Bounds()
		if lo != tt.lo || hi != tt.hi || tt.g.Negative() != tt.negative {
			t.Errorf("%s: bounds %d..%d negative %t, want %d..%d %t", tt.name, lo, hi, tt.g.Negative(), tt.lo, tt.hi, tt.negative)
		}
	}
	if _, err := (&Grader{Regex: "a", Skill: "b"}).Kind(); err == nil {
		t.Error("Kind accepted a grader with 2 checks")
	}
}

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "eval.yaml"), "arms: [with, bogus]\n")
	write(t, filepath.Join(dir, "neg", "case.yaml"), "prompt: p\nskills: [prose]\ngraders:\n  - command: hq\n    max: 0\n")
	write(t, filepath.Join(dir, "bad", "case.yaml"), "prompt: p\ngraders:\n  - regex: '('\n  - order: [{tool: read}, {skill: prose, command: hq}]\n")
	write(t, filepath.Join(dir, "trig", "case.yaml"), "kind: trigger\nprompt: p\n")
	write(t, filepath.Join(dir, "fnot", "case.yaml"), "prompt: p\ngraders:\n  - file: a.txt\n    match: x\n    not: true\n")
	write(t, filepath.Join(dir, "mixed", "case.yaml"), "kind: trigger\nprompt: p\nexpect: [prose, none]\n")
	write(t, filepath.Join(dir, "manual", "case.yaml"), "kind: trigger\nprompt: p\nexpect: [prose, support]\n")
	s, err := Load(filepath.Join(dir, "eval.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var msgs []string
	for _, p := range s.Check([]string{"prose", "support"}, []string{"support"}) {
		msgs = append(msgs, p.String())
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{
		`arm "bogus"`,
		"passes when the agent does nothing",
		"error parsing regexp",
		"trigger case needs expect",
		"1 task cases, reports give no verdict below 5",
		"not has no effect on file graders",
		"use none alone",
		"order step 2 needs exactly one of tool, command or skill",
		`skill "support" sets disable-model-invocation`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("Check output lacks %q:\n%s", want, all)
		}
	}
}
