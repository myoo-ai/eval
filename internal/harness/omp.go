package harness

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type ompHarness struct{}

func (ompHarness) DefaultModel() string { return "anthropic/claude-sonnet-5-5" }

func (ompHarness) Name() string { return Omp }

func (ompHarness) Locate(ctx context.Context) (Binary, error) {
	b, err := locate(ctx, "omp", "--version")
	if err != nil {
		return b, err
	}
	if dir, ok := underHome(b.Path); ok {
		b.Read = append(b.Read, dir)
	}
	return b, nil
}

// provider returns the omp provider id of a model selector such as
// "anthropic/claude-sonnet-5-5". A bare model name counts as Anthropic.
func provider(model string) string {
	if p, _, ok := strings.Cut(model, "/"); ok {
		return p
	}
	return "anthropic"
}

// providerHosts maps omp provider ids to the API hosts they call.
var providerHosts = map[string][]string{
	"anthropic":      {"api.anthropic.com"},
	"openai":         {"api.openai.com"},
	"openai-codex":   {"chatgpt.com"},
	"google":         {"generativelanguage.googleapis.com"},
	"openrouter":     {"openrouter.ai"},
	"github-copilot": {"api.githubcopilot.com", "api.individual.githubcopilot.com", "api.github.com"},
	"xai":            {"api.x.ai"},
	"mistral":        {"api.mistral.ai"},
	"groq":           {"api.groq.com"},
	"deepseek":       {"api.deepseek.com"},
}

// providerEnv maps omp provider ids to the variable that carries their
// credential. Anthropic OAuth tokens use their own variable.
var providerEnv = map[string]string{
	"anthropic":      "ANTHROPIC_API_KEY",
	"openai":         "OPENAI_API_KEY",
	"openai-codex":   "OPENAI_CODEX_OAUTH_TOKEN",
	"google":         "GEMINI_API_KEY",
	"openrouter":     "OPENROUTER_API_KEY",
	"github-copilot": "COPILOT_GITHUB_TOKEN",
	"xai":            "XAI_API_KEY",
	"mistral":        "MISTRAL_API_KEY",
	"groq":           "GROQ_API_KEY",
	"deepseek":       "DEEPSEEK_API_KEY",
}

func (ompHarness) Hosts(model string) []string {
	return providerHosts[provider(model)]
}

// Credentials takes the provider credential from the host environment, or
// asks the host's omp for a current access token. The sandbox never gets
// omp's credential store, so a refresh inside it cannot rotate the host's
// refresh token.
func (ompHarness) Credentials(ctx context.Context, model string) (map[string]string, error) {
	prov := provider(model)
	envName, known := providerEnv[prov]
	if !known {
		return nil, fmt.Errorf("omp provider %q has no known credential variable, pass it with pass_env in eval.yml", prov)
	}
	names := []string{envName}
	if prov == "anthropic" {
		names = []string{"ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}
	}
	if name, val, ok := firstEnv(names...); ok {
		return map[string]string{name: val}, nil
	}
	tctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(tctx, "omp", "token", prov)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("get %s credential with `omp token %s`: %w: %s", prov, prov, err, strings.TrimSpace(stderr.String()))
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return nil, fmt.Errorf("`omp token %s` printed no credential, log in with `omp login %s`", prov, prov)
	}
	if prov == "anthropic" && strings.HasPrefix(token, "sk-ant-oat") {
		envName = "ANTHROPIC_OAUTH_TOKEN"
	}
	return map[string]string{envName: token}, nil
}

func (ompHarness) Prepare(bin Binary, req *Request) (*Launch, error) {
	agentDir := filepath.Join(req.Home, ".omp", "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", agentDir, err)
	}
	for dir, paths := range map[string][]string{"skills": req.Skills, "agents": req.Agents, "rules": req.Rules} {
		if err := copyInto(filepath.Join(agentDir, dir), paths); err != nil {
			return nil, err
		}
	}
	// --offline keeps omp's model discovery and helper services on the
	// active provider, so the proxy log shows what the agent itself did.
	argv := []string{bin.Path, "-p", "--mode", "json", "--no-title", "--offline", "--approval-mode", "yolo"}
	// Sessions stay in the agent directory under the run's HOME, so a
	// later try can continue them. A judge never continues.
	switch {
	case req.Continue:
		argv = append(argv, "--continue")
	case req.NoTools:
		argv = append(argv, "--no-session")
	}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	if req.NoTools {
		argv = append(argv, "--no-tools", "--no-skills", "--no-rules", "--no-context-files", "--no-extensions", "--no-lsp")
	}
	if req.System != "" {
		argv = append(argv, "--system-prompt", req.System)
	}
	if req.Timeout > 0 {
		argv = append(argv, "--max-time", strconv.Itoa(int(req.Timeout.Seconds())))
	}
	for _, p := range req.Plugins {
		argv = append(argv, "--plugin-dir", p)
	}
	argv = append(argv, req.Args...)
	l := &Launch{
		Argv: append(argv, req.Prompt),
		Env:  map[string]string{"PI_CODING_AGENT_DIR": agentDir, "PI_NO_TITLE": "1", "PI_NOTIFICATIONS": "off"},
	}
	if req.MaxTurns > 0 && !req.NoTools {
		l.Notes = append(l.Notes, "omp has no turn limit, max_turns was not applied")
	}
	return l, nil
}

func (ompHarness) NewParser() Parser { return newOmpParser() }
