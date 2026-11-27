package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

type claudeHarness struct{}

func (claudeHarness) Name() string { return Claude }

func (claudeHarness) DefaultModel() string { return "claude-sonnet-5-5" }

func (claudeHarness) Locate(ctx context.Context) (Binary, error) {
	b, err := locate(ctx, "claude", "--version")
	if err != nil {
		return b, err
	}
	if dir, ok := underHome(b.Path); ok {
		b.Read = append(b.Read, dir)
	}
	return b, nil
}

func (claudeHarness) Hosts(string) []string {
	return []string{"api.anthropic.com"}
}

// Credentials passes through a long-lived token the user created for this
// purpose. A login copied from the keychain would rotate its refresh token
// inside the sandbox and log the host out.
func (claudeHarness) Credentials(context.Context, string) (map[string]string, error) {
	name, val, ok := firstEnv("CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN")
	if !ok {
		return nil, errors.New("claude needs CLAUDE_CODE_OAUTH_TOKEN (create one with `claude setup-token`) or ANTHROPIC_API_KEY in the environment")
	}
	return map[string]string{name: val}, nil
}

func (claudeHarness) Prepare(bin Binary, req *Request) (*Launch, error) {
	config := filepath.Join(req.Home, ".claude")
	if err := os.MkdirAll(config, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", config, err)
	}
	if err := mergeClaudeSettings(filepath.Join(config, "settings.json")); err != nil {
		return nil, err
	}
	// CLAUDE_CODE_SUBPROCESS_ENV_SCRUB would be the natural hardening, but
	// it forces the default permission mode, and the agent then asks for
	// approvals nobody can give in print mode.
	l := &Launch{
		Env: map[string]string{
			"CLAUDE_CONFIG_DIR":   config,
			"DISABLE_AUTOUPDATER": "1",
			"CLAUDE_CODE_TMPDIR":  req.Tmp,
		},
	}
	if err := copyInto(filepath.Join(config, "skills"), req.Skills); err != nil {
		return nil, err
	}
	if err := copyInto(filepath.Join(config, "agents"), req.Agents); err != nil {
		return nil, err
	}
	if len(req.Rules) > 0 {
		l.Notes = append(l.Notes, "claude has no rules, the arm's rules were not installed")
	}
	argv := []string{bin.Path, "-p", req.Prompt, "--output-format", "stream-json", "--verbose"}
	if req.Continue {
		argv = append(argv, "--continue")
	}
	if req.NoTools {
		argv = append(argv, "--tools", "", "--strict-mcp-config", "--max-turns", "1")
	} else {
		argv = append(argv, "--dangerously-skip-permissions")
	}
	if req.System != "" {
		argv = append(argv, "--system-prompt", req.System)
	}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	if req.MaxTurns > 0 && !req.NoTools {
		argv = append(argv, "--max-turns", strconv.Itoa(req.MaxTurns))
	}
	for _, p := range req.Plugins {
		argv = append(argv, "--plugin-dir", p)
	}
	l.Argv = append(argv, req.Args...)
	return l, nil
}

// mergeClaudeSettings turns off Claude Code's own sandbox and updates in
// settings.json and keeps every other key, such as settings a case's setup
// wrote for the agent to find.
func mergeClaudeSettings(path string) error {
	settings := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read %s: %w", path, err)
	}
	sandbox, _ := settings["sandbox"].(map[string]any)
	if sandbox == nil {
		sandbox = map[string]any{}
	}
	sandbox["enabled"] = false
	settings["sandbox"], settings["autoUpdates"] = sandbox, false
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("write claude settings: %w", err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		return fmt.Errorf("write claude settings: %w", err)
	}
	return nil
}

func (claudeHarness) NewParser() Parser { return newClaudeParser() }
