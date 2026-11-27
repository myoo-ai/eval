package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// agyHarness runs Google's Antigravity CLI (agy) in headless print mode.
type agyHarness struct{}

func (agyHarness) Name() string { return Antigravity }

// DefaultModel leaves the model to agy, which cannot run Sonnet with an
// API key.
func (agyHarness) DefaultModel() string { return "" }

func (agyHarness) Locate(ctx context.Context) (Binary, error) {
	b, err := locate(ctx, "agy", "--version")
	if err != nil {
		return b, err
	}
	if dir, ok := underHome(b.Path); ok {
		b.Read = append(b.Read, dir)
	}
	return b, nil
}

func (agyHarness) Hosts(string) []string {
	return []string{"generativelanguage.googleapis.com"}
}

// Credentials passes a Gemini API key through. agy's default Google login
// keeps its tokens in the OS keychain, which the sandbox cannot reach.
func (agyHarness) Credentials(context.Context, string) (map[string]string, error) {
	val := os.Getenv("GEMINI_API_KEY")
	if val == "" {
		return nil, errors.New("antigravity needs GEMINI_API_KEY in the environment")
	}
	return map[string]string{"GEMINI_API_KEY": val}, nil
}

// agyDenyAll lists a deny rule for every permission action agy checks.
var agyDenyAll = []string{"read_file(*)", "write_file(*)", "read_url(*)", "execute_url(*)", "download_url(*)", "command(*)", "mcp(*)"}

type agySettings struct {
	// ModelProvider gemini makes agy use GEMINI_API_KEY instead of a
	// Google login.
	ModelProvider string          `json:"modelProvider"`
	Permissions   *agyPermissions `json:"permissions,omitempty"`
}

type agyPermissions struct {
	Deny []string `json:"deny"`
}

func (agyHarness) Prepare(bin Binary, req *Request) (*Launch, error) {
	gemini := filepath.Join(req.Home, ".gemini")
	config := filepath.Join(gemini, "config")
	l := &Launch{Env: map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "true"}}
	if err := writeAgySettings(gemini, req.NoTools); err != nil {
		return nil, err
	}
	notes, err := installSkills(Antigravity, filepath.Join(config, "skills"), req)
	if err != nil {
		return nil, err
	}
	l.Notes = notes
	if err := copyInto(filepath.Join(config, "rules"), req.Rules); err != nil {
		return nil, err
	}
	if len(req.Agents) > 0 {
		l.Notes = append(l.Notes, "antigravity agents were not installed, their format is not supported")
	}
	if req.NoTools {
		// agy has no system prompt flag. Its global rules file is the
		// closest place, and the deny rules in settings take the tools.
		if err := writeAgyRules(config, req.System); err != nil {
			return nil, err
		}
		l.Notes = append(l.Notes, "antigravity judge mode is unverified, the system prompt went into the global rules and the tools were denied in settings")
	}
	argv := []string{bin.Path, "-p", req.Prompt, "--output-format", "stream-json"}
	if req.Continue {
		argv = append(argv, "--continue")
	}
	if !req.NoTools {
		argv = append(argv, "--dangerously-skip-permissions")
	}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	if req.Timeout > 0 {
		argv = append(argv, "--print-timeout", strconv.Itoa(int(req.Timeout.Seconds()))+"s")
	}
	l.Argv = append(argv, req.Args...)
	if req.MaxTurns > 0 && !req.NoTools {
		l.Notes = append(l.Notes, "antigravity has no turn limit, max_turns was not applied")
	}
	return l, nil
}

func writeAgySettings(gemini string, denyAll bool) error {
	dir := filepath.Join(gemini, "antigravity-cli")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	s := agySettings{ModelProvider: "gemini"}
	if denyAll {
		s.Permissions = &agyPermissions{Deny: agyDenyAll}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode antigravity settings: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write antigravity settings: %w", err)
	}
	return nil
}

func writeAgyRules(config, system string) error {
	if system == "" {
		return nil
	}
	if err := os.MkdirAll(config, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", config, err)
	}
	if err := os.WriteFile(filepath.Join(config, "AGENTS.md"), []byte(system+"\n"), 0o644); err != nil {
		return fmt.Errorf("write antigravity system prompt: %w", err)
	}
	return nil
}

func (agyHarness) NewParser() Parser { return newAgyParser() }
