package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// codexHarness runs OpenAI's Codex CLI through `codex exec --json`.
type codexHarness struct{}

func (codexHarness) Name() string { return Codex }

// DefaultModel leaves the model to Codex, which cannot run Sonnet.
func (codexHarness) DefaultModel() string { return "" }

func (codexHarness) Locate(ctx context.Context) (Binary, error) {
	b, err := locate(ctx, "codex", "--version")
	if err != nil {
		return b, err
	}
	if dir, ok := underHome(b.Path); ok {
		b.Read = append(b.Read, dir)
	}
	return b, nil
}

func (codexHarness) Hosts(string) []string {
	return []string{"api.openai.com"}
}

// Credentials passes an API key through from the host environment. A
// ChatGPT login lives in auth.json with a refresh token the sandbox must
// not rotate. `codex exec` reads CODEX_API_KEY, so an OPENAI_API_KEY is
// handed over under that name too.
func (codexHarness) Credentials(context.Context, string) (map[string]string, error) {
	name, val, ok := firstEnv("CODEX_API_KEY", "OPENAI_API_KEY")
	if !ok {
		return nil, errors.New("codex needs CODEX_API_KEY or OPENAI_API_KEY in the environment")
	}
	return map[string]string{name: val, "CODEX_API_KEY": val}, nil
}

func (codexHarness) Prepare(bin Binary, req *Request) (*Launch, error) {
	codexHome := filepath.Join(req.Home, ".codex")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", codexHome, err)
	}
	l := &Launch{Env: map[string]string{"CODEX_HOME": codexHome}}
	notes, err := installArm(Codex, filepath.Join(req.Home, ".agents", "skills"), filepath.Join(codexHome, "AGENTS.md"), req)
	if err != nil {
		return nil, err
	}
	l.Notes = notes
	argv := []string{bin.Path, "exec"}
	if req.Continue {
		argv = append(argv, "resume", "--last")
	}
	argv = append(argv, "--json", "--skip-git-repo-check",
		"-c", "check_for_update_on_startup=false", "-c", "analytics.enabled=false", "-c", "feedback.enabled=false")
	if req.Model != "" {
		argv = append(argv, "-m", req.Model)
	}
	if req.NoTools {
		judge, err := codexJudge(codexHome, req.System)
		if err != nil {
			return nil, err
		}
		argv = append(argv, judge...)
		l.Notes = append(l.Notes, "codex judge mode is unverified, no run with credentials has checked that it answers without tools")
	} else {
		argv = append(argv, "--dangerously-bypass-approvals-and-sandbox")
	}
	argv = append(argv, req.Args...)
	l.Argv = append(argv, req.Prompt)
	if req.MaxTurns > 0 && !req.NoTools {
		l.Notes = append(l.Notes, "codex has no turn limit, max_turns was not applied")
	}
	return l, nil
}

// codexJudge returns the flags that strip Codex down to a model answering
// from its prompt. Codex has no switch for all tools, so each tool family
// goes off on its own, and the system prompt replaces the built-in
// instructions through a file.
func codexJudge(codexHome, system string) ([]string, error) {
	args := []string{"--ephemeral", "-s", "read-only", "--disable", "shell_tool", "--disable", "apps",
		"-c", `web_search="disabled"`, "-c", "skills.bundled.enabled=false"}
	if system == "" {
		return args, nil
	}
	path := filepath.Join(codexHome, "judge-instructions.md")
	if err := os.WriteFile(path, []byte(system), 0o644); err != nil {
		return nil, fmt.Errorf("write codex system prompt: %w", err)
	}
	return append(args, "-c", "model_instructions_file="+path), nil
}

func (codexHarness) NewParser() Parser { return newCodexParser() }
