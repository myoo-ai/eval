package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// piHarness runs pi (@mariozechner/pi-coding-agent), the agent omp grew
// out of. Its JSON stream matches omp's.
type piHarness struct{}

func (piHarness) Name() string { return Pi }

func (piHarness) DefaultModel() string { return "anthropic/claude-sonnet-5-5" }

func (piHarness) Locate(ctx context.Context) (Binary, error) {
	b, err := locate(ctx, "pi", "--version")
	if err != nil {
		return b, err
	}
	if dir, ok := underHome(b.Path); ok {
		b.Read = append(b.Read, dir)
	}
	return b, nil
}

// piProviderEnv maps pi provider ids to the variables pi reads their
// credential from, most preferred first.
var piProviderEnv = map[string][]string{
	"anthropic":      {"ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
	"openai":         {"OPENAI_API_KEY"},
	"google":         {"GEMINI_API_KEY"},
	"openrouter":     {"OPENROUTER_API_KEY"},
	"github-copilot": {"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"},
	"xai":            {"XAI_API_KEY"},
	"mistral":        {"MISTRAL_API_KEY"},
	"groq":           {"GROQ_API_KEY"},
	"deepseek":       {"DEEPSEEK_API_KEY"},
}

func (piHarness) Hosts(model string) []string {
	return providerHosts[provider(model)]
}

// Credentials passes the provider credential through from the host
// environment. pi keeps OAuth logins in its own auth.json, which the
// sandbox never gets.
func (piHarness) Credentials(_ context.Context, model string) (map[string]string, error) {
	prov := provider(model)
	names, known := piProviderEnv[prov]
	if !known {
		return nil, fmt.Errorf("pi provider %q has no known credential variable, pass it with pass_env in eval.yml", prov)
	}
	name, val, ok := firstEnv(names...)
	if !ok {
		return nil, fmt.Errorf("pi needs %s in the environment for provider %s", strings.Join(names, " or "), prov)
	}
	return map[string]string{name: val}, nil
}

func (piHarness) Prepare(bin Binary, req *Request) (*Launch, error) {
	agentDir := filepath.Join(req.Home, ".pi", "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", agentDir, err)
	}
	l := &Launch{Env: map[string]string{"PI_CODING_AGENT_DIR": agentDir, "PI_OFFLINE": "1"}}
	notes, err := installArm(Pi, filepath.Join(agentDir, "skills"), filepath.Join(agentDir, "AGENTS.md"), req)
	if err != nil {
		return nil, err
	}
	l.Notes = notes
	// pi runs tools without asking, so it needs no approval flag.
	argv := []string{bin.Path, "-p", "--mode", "json", "--offline"}
	switch {
	case req.Continue:
		argv = append(argv, "--continue")
	case req.NoTools:
		argv = append(argv, "--no-session")
	}
	if req.Model != "" {
		if !strings.Contains(req.Model, "/") {
			argv = append(argv, "--provider", provider(req.Model))
		}
		argv = append(argv, "--model", req.Model)
	}
	if req.NoTools {
		argv = append(argv, "--no-tools", "--no-skills", "--no-extensions", "--no-context-files", "--no-prompt-templates")
	}
	if req.System != "" {
		argv = append(argv, "--system-prompt", req.System)
	}
	argv = append(argv, req.Args...)
	l.Argv = append(argv, req.Prompt)
	if req.MaxTurns > 0 && !req.NoTools {
		l.Notes = append(l.Notes, "pi has no turn limit, max_turns was not applied")
	}
	return l, nil
}

func (piHarness) NewParser() Parser {
	p := newOmpParser()
	p.t.Harness = Pi
	return p
}
