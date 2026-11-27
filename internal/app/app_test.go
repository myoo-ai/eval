package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myoo-ai/eval/internal/cli"
)

func runApp(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := Run(args, &cli.Env{Stdout: &out, Stderr: &out, Dir: dir, Version: "test"})
	return code, out.String()
}

func TestInitThenCheck(t *testing.T) {
	dir := t.TempDir()
	skill := filepath.Join(dir, "skills", "greet", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: greet\ndescription: Greets people like a pirate. Use when asked to greet someone.\n---\nSay Ahoy.\n"
	if err := os.WriteFile(skill, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := runApp(t, dir, "init"); code != 0 {
		t.Fatalf("init exit %d\n%s", code, out)
	}
	if code, out := runApp(t, dir, "init"); code == 0 {
		t.Errorf("second init overwrote files\n%s", out)
	}
	code, out := runApp(t, dir, "check")
	if code != 0 {
		t.Fatalf("check of the init templates exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "greet") {
		t.Errorf("check output does not mention the greet skill\n%s", out)
	}

	bad := filepath.Join(dir, "evals", "example-task", "case.yml")
	if err := os.WriteFile(bad, []byte("prompt: hi\ngraders:\n  - regx: typo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := runApp(t, dir, "check"); code == 0 {
		t.Errorf("check accepted an unknown grader field\n%s", out)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"nope"}, {"run", "--no-such-flag"}, {"report", "a", "b", "c"}} {
		if code, out := runApp(t, t.TempDir(), args...); code != 2 {
			t.Errorf("%v exit %d, want 2\n%s", args, code, out)
		}
	}
}

// TestVerifyRejectsBrokenGraders covers a grader that errs instead of
// grading, here an invalid regex. Its error must not count as the failing
// grader that the untouched workspace needs, nor slip past a solution.
func TestVerifyRejectsBrokenGraders(t *testing.T) {
	dir := t.TempDir()
	solution := filepath.Join(dir, "solution")
	files := map[string]string{
		"evals/eval.yml":               "runs: 3\n",
		"evals/c/workspace/a.txt":      "hello\n",
		"solution/a.txt":               "bye\n",
		"evals/c/case.yml":             "prompt: say bye in a.txt\ngraders:\n  - name: says bye\n    file: a.txt\n    match: bye\n",
		"evals/broken/workspace/a.txt": "hello\n",
		"evals/broken/case.yml":        "prompt: say bye in a.txt\ngraders:\n  - name: says bye\n    file: a.txt\n    match: bye\n  - name: broken pattern\n    file: a.txt\n    match: '('\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	unsafe := []string{"--sandbox", "none", "--unsafe-no-sandbox"}
	tests := []struct {
		args []string
		want int
	}{
		{[]string{"verify", "c"}, 0},
		{[]string{"verify", "c", solution}, 0},
		{[]string{"verify", "broken"}, 1},
		{[]string{"verify", "broken", solution}, 1},
	}
	for _, tt := range tests {
		code, out := runApp(t, dir, append(tt.args, unsafe...)...)
		if code != tt.want {
			t.Errorf("%v exit %d, want %d\n%s", tt.args, code, tt.want, out)
		}
		if tt.want == 1 && !strings.Contains(out, "broken and could not grade") {
			t.Errorf("%v does not name the broken grader\n%s", tt.args, out)
		}
	}
}
