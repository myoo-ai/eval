package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLocateScriptInterpreter(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"env-agent":    "#!/usr/bin/env -S sh -e\necho hi\n",
		"direct-agent": "#!" + sh + "\necho hi\n",
		"binary-agent": "\x7fELF",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	b, err := locate(t.Context(), "env-agent")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(b.Dirs, filepath.Dir(sh)) || !slices.Contains(b.Read, filepath.Dir(sh)) {
		t.Errorf("env script: Dirs %v Read %v, want both to hold %s", b.Dirs, b.Read, filepath.Dir(sh))
	}
	if b, err = locate(t.Context(), "direct-agent"); err != nil {
		t.Fatal(err)
	}
	if len(b.Dirs) != 0 || !slices.Contains(b.Read, filepath.Dir(sh)) {
		t.Errorf("direct script: Dirs %v Read %v, want no Dirs and %s readable", b.Dirs, b.Read, filepath.Dir(sh))
	}
	if b, err = locate(t.Context(), "binary-agent"); err != nil {
		t.Fatal(err)
	}
	if len(b.Dirs) != 0 || len(b.Read) != 1 {
		t.Errorf("binary: Dirs %v Read %v, want only its own directory", b.Dirs, b.Read)
	}
}

func TestBuiltins(t *testing.T) {
	if want := []string{"omp", "claude", "pi", "codex", "antigravity"}; !slices.Equal(Builtins, want) {
		t.Fatalf("Builtins = %v, want %v", Builtins, want)
	}
	models := map[string]string{
		Omp:         "anthropic/claude-sonnet-5-5",
		Claude:      "claude-sonnet-5-5",
		Pi:          "anthropic/claude-sonnet-5-5",
		Codex:       "",
		Antigravity: "",
	}
	for _, name := range Builtins {
		h, err := Get(name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name() != name || h.DefaultModel() != models[name] {
			t.Errorf("Get(%s) = %s with default model %q, want %q", name, h.Name(), h.DefaultModel(), models[name])
		}
	}
	if _, err := Get("aider", nil); err == nil || !strings.Contains(err.Error(), "omp, claude, pi, codex, antigravity") {
		t.Errorf("Get(aider) error = %v, want it to list the built-ins", err)
	}
}

func TestInstalledOrder(t *testing.T) {
	dir := t.TempDir()
	for _, bin := range []string{"agy", "pi", "omp", "gemini"} {
		if err := os.WriteFile(filepath.Join(dir, bin), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	if got, want := Installed(), []string{Omp, Pi, Antigravity}; !slices.Equal(got, want) {
		t.Errorf("Installed() = %v, want %v", got, want)
	}
}
