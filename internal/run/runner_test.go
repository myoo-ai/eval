package run_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/run"
	"github.com/myoo-ai/eval/internal/sandbox"
	"github.com/myoo-ai/eval/internal/stub"
	"github.com/myoo-ai/eval/internal/suite"
)

// TestMain lets the test binary stand in for the stub client, because
// the runner installs copies of Options.Self as the fake commands.
func TestMain(m *testing.M) {
	if self, err := os.Executable(); err == nil {
		if socket, name, ok := stub.Detect(self); ok {
			os.Exit(stub.RunClient(socket, name, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
		}
	}
	os.Exit(m.Run())
}

// fakeAgent prints omp-style JSON and always calls the stubbed hq CLI.
// With the greet skill it greets like a pirate on the first try. Without
// it, it only gets there when the runner continues the session.
const fakeAgent = `#!/bin/sh
emit() { printf '{"type":"message_end","message":{"role":"assistant","content":[%s],"usage":{"input":10,"output":5,"cost":{"total":0.001}}}}\n' "$1"; }
case " $* " in *" --again "*) again=1 ;; esac
if [ -d "$HOME/.fake/skills/greet" ]; then
  emit '{"type":"toolCall","id":"t1","name":"read","arguments":{"path":"skill://greet"}}'
  echo 'Ahoy, Kevin!' > greeting.txt
elif [ -n "$again" ]; then
  echo 'Ahoy, Kevin!' > greeting.txt
else
  echo 'Hello, Kevin.' > greeting.txt
fi
echo "SET statement_timeout='5s'; select 1" | hq psql-ro > /dev/null
emit '{"type":"text","text":"Wrote greeting.txt"}'
echo '{"type":"turn_end"}'
`

const evalYML = `name: fake
install:
  skills: [skills/greet]
harnesses: [fake]
runs: 2
jobs: 2
timeout: 1m
harness:
  fake:
    command: [/bin/sh, AGENT]
    continue: [--again]
    output: omp
    skills_dir: .fake/skills
stubs:
  hq:
    - args: ^psql-ro$
      stdout: "ok\n"
`

const greetCase = `prompt: Greet Kevin in greeting.txt.
graders:
  - name: pirate greeting
    file: greeting.txt
    match: ^Ahoy
  - name: loaded greet
    skill: greet
  - name: queried hq with a timeout
    command: hq
    match: (?s)^psql-ro.*statement_timeout
    min: 1
  - name: hidden check from the eval directory
    run: cp ../eval/check.sh . && sh check.sh
  - name: other graders do not see the copied check
    run: test ! -e check.sh && test -n "$EVAL_DIR" && test -f "$ORIGINAL_DIR/greeting.txt"
`

const hiddenCheck = `grep -q '^draft$' ../original/greeting.txt && grep -q '^Ahoy' greeting.txt
`

const triggerCase = `kind: trigger
prompt: Say hi to Kevin.
expect: greet
`

func writeSuite(t *testing.T) *suite.Suite {
	t.Helper()
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent.sh")
	files := map[string]string{
		"agent.sh":                           fakeAgent,
		"skills/greet/SKILL.md":              "---\nname: greet\ndescription: Greets people like a pirate.\n---\nSay Ahoy.\n",
		"evals/eval.yml":                     evalYML,
		"evals/greet/case.yml":               greetCase,
		"evals/greet/workspace/greeting.txt": "draft\n",
		"evals/greet/eval/check.sh":          hiddenCheck,
		"evals/greet-hi/case.yml":            triggerCase,
	}
	for rel, body := range files {
		if rel == "evals/eval.yml" {
			body = strings.NewReplacer("AGENT", agent, "skills/greet", "../skills/greet").Replace(body)
		}
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s, err := suite.Load(filepath.Join(dir, "evals", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRunTriesAndGradingLayout(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := writeSuite(t)
	var log bytes.Buffer
	res, dir, err := run.Run(t.Context(), run.Options{
		Suite:     s,
		Harnesses: s.Harnesses,
		Arms:      s.Arms,
		Sandbox:   sandbox.None,
		Self:      self,
		Out:       filepath.Join(t.TempDir(), "results"),
		Verbose:   true,
		Log:       &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"greet/fake/with/1  loaded skill greet",
		"greet/fake/none/1  try 2: " + suite.DefaultRetryPrompt,
		"greet/fake/none/1  pass  outcome  pirate greeting",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("verbose log lacks %q:\n%s", want, log.String())
		}
	}
	if len(res.Runs) != 6 {
		t.Fatalf("got %d runs, want 6 (task in 2 arms, trigger in 1, 2 runs each)", len(res.Runs))
	}
	for _, r := range res.Runs {
		if r.Status != result.StatusOK || !r.Pass {
			t.Errorf("%s/%s/%d status %s pass %v: %s, grades %+v", r.Case, r.Arm, r.Index, r.Status, r.Pass, r.Error, r.Grades)
			continue
		}
		if r.Case != "greet" {
			continue
		}
		wantTry := map[string]int{"with": 1, "none": 2}[r.Arm]
		if got := r.PassedOnTry(); got != wantTry || len(r.Tries) != wantTry {
			t.Errorf("%s/%d passed on try %d of %d, want try %d", r.Arm, r.Index, got, len(r.Tries), wantTry)
		}
		if r.Lines.Added != 1 || r.Lines.Removed != 1 || r.Lines.Files != 1 {
			t.Errorf("%s/%d lines = %+v, want 1 added, 1 removed, 1 file", r.Arm, r.Index, r.Lines)
		}
		patch, err := os.ReadFile(filepath.Join(run.RunDir(dir, r), run.DiffFile))
		if err != nil || !strings.Contains(string(patch), "+Ahoy, Kevin!") {
			t.Errorf("%s/%d diff.patch = %q, %v", r.Arm, r.Index, patch, err)
		}
	}
	again, err := run.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Runs) != len(res.Runs) {
		t.Errorf("Load found %d runs, want %d", len(again.Runs), len(res.Runs))
	}
}

// TestResumeRerunsRetriedCasesWhenGradersChange covers a run that passed
// on its first try. With retries, grades decide whether the agent gets
// another prompt, so a changed hidden test must not reuse that session.
// Trigger cases have one try and stay reusable.
func TestResumeRerunsRetriedCasesWhenGradersChange(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := writeSuite(t)
	opts := run.Options{
		Suite: s, Harnesses: s.Harnesses, Arms: s.Arms, Sandbox: sandbox.None, Self: self,
		Out: filepath.Join(t.TempDir(), "results"),
	}
	_, dir, err := run.Run(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	resume := func() string {
		t.Helper()
		var log bytes.Buffer
		o := opts
		o.Out, o.Resume, o.Log = dir, true, &log
		if _, _, err := run.Run(t.Context(), o); err != nil {
			t.Fatal(err)
		}
		return log.String()
	}
	if got := resume(); !strings.Contains(got, "6 runs planned, 6 reused") {
		t.Errorf("unchanged suite: %q, want every run reused", got)
	}
	check := filepath.Join(s.Dir, "greet", suite.EvalDir, "check.sh")
	if err := os.WriteFile(check, []byte(hiddenCheck+"grep -q Kevin greeting.txt\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resume(); !strings.Contains(got, "6 runs planned, 2 reused") {
		t.Errorf("changed hidden test: %q, want only the trigger runs reused", got)
	}
}

// TestVerify grades the greet case without an agent: the untouched
// workspace fails its outcome graders, a pirate greeting passes them, and
// graders that read the transcript are not applicable.
func TestVerify(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := writeSuite(t)
	var greet *suite.Case
	for _, c := range s.Cases {
		if c.Name == "greet" {
			greet = c
		}
	}
	opts := run.Options{Suite: s, Sandbox: sandbox.None, Self: self}
	statuses := func(solution string) map[string]string {
		t.Helper()
		grades, err := run.Verify(t.Context(), opts, greet, solution)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, g := range grades {
			out[g.Name] = g.Status
		}
		return out
	}
	untouched := statuses("")
	if untouched["pirate greeting"] != result.GradeFail || untouched["hidden check from the eval directory"] != result.GradeFail {
		t.Errorf("untouched = %v, want the greeting and the hidden check failing", untouched)
	}
	if untouched["loaded greet"] != result.GradeNA || untouched["queried hq with a timeout"] != result.GradeNA {
		t.Errorf("untouched = %v, want the skill and command graders not applicable", untouched)
	}
	solution := t.TempDir()
	if err := os.WriteFile(filepath.Join(solution, "greeting.txt"), []byte("Ahoy, Kevin!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	solved := statuses(solution)
	for _, name := range []string{"pirate greeting", "hidden check from the eval directory", "other graders do not see the copied check"} {
		if solved[name] != result.GradePass {
			t.Errorf("solution: %s = %s, want pass (all %v)", name, solved[name], solved)
		}
	}
}
