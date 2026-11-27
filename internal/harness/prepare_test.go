package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/myoo-ai/eval/internal/suite"
)

// armFiles writes a skill, a rule and a plugin with a skill and agents,
// the way a staged arm hands them to Prepare.
func armFiles(t *testing.T) (skills, rules, plugins []string) {
	t.Helper()
	src := t.TempDir()
	files := map[string]string{
		"skills/greet/SKILL.md":                  "---\nname: greet\n---\nSay hi.\n",
		"rules/style.md":                         "Use short sentences.\n",
		"plugin/skills/pdf/SKILL.md":             "---\nname: pdf\n---\nRead PDFs.\n",
		"plugin/agents/reviewer.md":              "Review code.\n",
		"plugin/.claude-plugin/plugin.json":      `{"name":"plugin"}`,
		"plugin/skills/pdf/references/format.md": "PDF notes.\n",
	}
	for rel, body := range files {
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return []string{filepath.Join(src, "skills/greet")}, []string{filepath.Join(src, "rules/style.md")}, []string{filepath.Join(src, "plugin")}
}

func prepare(t *testing.T, h Harness, req Request) (*Launch, string) {
	t.Helper()
	root := t.TempDir()
	req.Home, req.Work, req.Tmp = filepath.Join(root, "home"), filepath.Join(root, "work"), filepath.Join(root, "tmp")
	l, err := h.Prepare(Binary{Path: "/bin/agent"}, &req)
	if err != nil {
		t.Fatal(err)
	}
	if l.Argv[0] != "/bin/agent" {
		t.Errorf("argv[0] = %q, want the binary", l.Argv[0])
	}
	return l, req.Home
}

// hasSeq reports whether seq appears in argv as consecutive arguments.
func hasSeq(argv []string, seq ...string) bool {
	for i := range len(argv) - len(seq) + 1 {
		if slices.Equal(argv[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

func mustArgs(t *testing.T, argv []string, seqs ...[]string) {
	t.Helper()
	for _, s := range seqs {
		if !hasSeq(argv, s...) {
			t.Errorf("argv %q lacks %q", argv, s)
		}
	}
}

func noArgs(t *testing.T, argv []string, args ...string) {
	t.Helper()
	for _, a := range args {
		if slices.Contains(argv, a) {
			t.Errorf("argv %q has %q", argv, a)
		}
	}
}

func mustFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read installed file: %v", err)
		return
	}
	if !strings.Contains(string(data), want) {
		t.Errorf("%s = %q, want it to hold %q", path, data, want)
	}
}

func judgeRequest() Request {
	return Request{Prompt: "Grade this.", Model: "m", NoTools: true, System: "You are a judge."}
}

func TestPrepareOmp(t *testing.T) {
	l, home := prepare(t, ompHarness{}, Request{Prompt: "go", Model: "anthropic/claude-haiku-5-5"})
	mustArgs(t, l.Argv, []string{"-p", "--mode", "json"}, []string{"--approval-mode", "yolo"})
	noArgs(t, l.Argv, "--no-session", "--continue")
	if l.Env["PI_CODING_AGENT_DIR"] != filepath.Join(home, ".omp", "agent") {
		t.Errorf("agent dir = %q", l.Env["PI_CODING_AGENT_DIR"])
	}
	l, _ = prepare(t, ompHarness{}, Request{Prompt: "again", Continue: true})
	mustArgs(t, l.Argv, []string{"--continue"})
	noArgs(t, l.Argv, "--no-session")
	if l.Argv[len(l.Argv)-1] != "again" {
		t.Errorf("prompt is not last in %q", l.Argv)
	}
	l, _ = prepare(t, ompHarness{}, judgeRequest())
	mustArgs(t, l.Argv, []string{"--no-session"}, []string{"--no-tools"}, []string{"--system-prompt", "You are a judge."})
}

func TestPrepareClaude(t *testing.T) {
	l, _ := prepare(t, claudeHarness{}, Request{Prompt: "go"})
	noArgs(t, l.Argv, "--continue")
	mustArgs(t, l.Argv, []string{"--dangerously-skip-permissions"})
	l, _ = prepare(t, claudeHarness{}, Request{Prompt: "again", Continue: true})
	mustArgs(t, l.Argv, []string{"-p", "again"}, []string{"--continue"})
	l, _ = prepare(t, claudeHarness{}, judgeRequest())
	mustArgs(t, l.Argv, []string{"--tools", ""}, []string{"--system-prompt", "You are a judge."})
}

// TestClaudeKeepsSetupSettings covers a case whose setup wrote Claude Code
// settings for the agent to find. Prepare must keep them.
func TestClaudeKeepsSetupSettings(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	setup := `{"model":"opus","sandbox":{"enabled":true,"excludedCommands":["git"]},"enabledPlugins":{"x@y":true}}`
	if err := os.WriteFile(path, []byte(setup), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (claudeHarness{}).Prepare(Binary{Path: "claude"}, &Request{Prompt: "go", Home: home, Work: t.TempDir(), Tmp: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Model       string          `json:"model"`
		AutoUpdates *bool           `json:"autoUpdates"`
		Plugins     map[string]bool `json:"enabledPlugins"`
		Sandbox     struct {
			Enabled  bool     `json:"enabled"`
			Excluded []string `json:"excludedCommands"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Model != "opus" || !got.Plugins["x@y"] || len(got.Sandbox.Excluded) != 1 || got.Sandbox.Enabled || got.AutoUpdates == nil || *got.AutoUpdates {
		t.Errorf("settings after Prepare = %s, want the setup's keys kept and sandbox and updates off", data)
	}
}

func TestPreparePi(t *testing.T) {
	skills, rules, plugins := armFiles(t)
	l, home := prepare(t, piHarness{}, Request{Prompt: "go", Model: "anthropic/claude-haiku-5-5", Skills: skills, Rules: rules, Plugins: plugins, MaxTurns: 5})
	agentDir := filepath.Join(home, ".pi", "agent")
	mustArgs(t, l.Argv, []string{"-p", "--mode", "json", "--offline"}, []string{"--model", "anthropic/claude-haiku-5-5"})
	noArgs(t, l.Argv, "--no-session", "--continue", "--no-tools", "--provider")
	if l.Argv[len(l.Argv)-1] != "go" {
		t.Errorf("prompt is not last in %q", l.Argv)
	}
	if l.Env["PI_CODING_AGENT_DIR"] != agentDir || l.Env["PI_OFFLINE"] != "1" {
		t.Errorf("env = %v", l.Env)
	}
	mustFile(t, filepath.Join(agentDir, "skills", "greet", "SKILL.md"), "Say hi.")
	mustFile(t, filepath.Join(agentDir, "skills", "pdf", "references", "format.md"), "PDF notes.")
	mustFile(t, filepath.Join(agentDir, "AGENTS.md"), "Use short sentences.")
	notes := strings.Join(l.Notes, "\n")
	if !strings.Contains(notes, "plugin plugin, its agents") || !strings.Contains(notes, "max_turns") {
		t.Errorf("notes = %q, want the plugin's agents and max_turns", notes)
	}

	l, _ = prepare(t, piHarness{}, Request{Prompt: "again", Model: "claude-haiku-5-5", Continue: true})
	mustArgs(t, l.Argv, []string{"--continue"}, []string{"--provider", "anthropic", "--model", "claude-haiku-5-5"})
	noArgs(t, l.Argv, "--no-session")

	l, _ = prepare(t, piHarness{}, judgeRequest())
	mustArgs(t, l.Argv, []string{"--no-session"}, []string{"--no-tools"}, []string{"--no-skills"}, []string{"--no-context-files"}, []string{"--system-prompt", "You are a judge."})
}

func TestPrepareCodex(t *testing.T) {
	skills, rules, plugins := armFiles(t)
	l, home := prepare(t, codexHarness{}, Request{Prompt: "go", Model: "gpt-5.5", Skills: skills, Rules: rules, Plugins: plugins})
	if !slices.Equal(l.Argv[1:3], []string{"exec", "--json"}) {
		t.Errorf("argv = %q, want exec --json first", l.Argv)
	}
	mustArgs(t, l.Argv, []string{"--dangerously-bypass-approvals-and-sandbox"}, []string{"-m", "gpt-5.5"},
		[]string{"-c", "check_for_update_on_startup=false"}, []string{"-c", "analytics.enabled=false"}, []string{"--skip-git-repo-check"})
	noArgs(t, l.Argv, "--ephemeral", "resume")
	if l.Argv[len(l.Argv)-1] != "go" {
		t.Errorf("prompt is not last in %q", l.Argv)
	}
	if l.Env["CODEX_HOME"] != filepath.Join(home, ".codex") {
		t.Errorf("CODEX_HOME = %q", l.Env["CODEX_HOME"])
	}
	mustFile(t, filepath.Join(home, ".agents", "skills", "greet", "SKILL.md"), "Say hi.")
	mustFile(t, filepath.Join(home, ".agents", "skills", "pdf", "SKILL.md"), "Read PDFs.")
	mustFile(t, filepath.Join(home, ".codex", "AGENTS.md"), "Use short sentences.")

	l, _ = prepare(t, codexHarness{}, Request{Prompt: "again", Continue: true})
	if !slices.Equal(l.Argv[1:4], []string{"exec", "resume", "--last"}) {
		t.Errorf("argv = %q, want exec resume --last", l.Argv)
	}
	mustArgs(t, l.Argv, []string{"--json"}, []string{"--dangerously-bypass-approvals-and-sandbox"})
	noArgs(t, l.Argv, "--ephemeral")
	if l.Argv[len(l.Argv)-1] != "again" {
		t.Errorf("prompt is not last in %q", l.Argv)
	}

	l, home = prepare(t, codexHarness{}, judgeRequest())
	instructions := filepath.Join(home, ".codex", "judge-instructions.md")
	mustArgs(t, l.Argv, []string{"--ephemeral"}, []string{"--disable", "shell_tool"}, []string{"--disable", "apps"},
		[]string{"-c", `web_search="disabled"`}, []string{"-c", "model_instructions_file=" + instructions})
	noArgs(t, l.Argv, "--dangerously-bypass-approvals-and-sandbox")
	mustFile(t, instructions, "You are a judge.")
}

func TestPrepareAntigravity(t *testing.T) {
	skills, rules, plugins := armFiles(t)
	l, home := prepare(t, agyHarness{}, Request{Prompt: "go", Model: "gemini-3-pro", Skills: skills, Rules: rules, Plugins: plugins, Timeout: 90 * time.Second})
	mustArgs(t, l.Argv, []string{"-p", "go"}, []string{"--output-format", "stream-json"}, []string{"--dangerously-skip-permissions"},
		[]string{"--model", "gemini-3-pro"}, []string{"--print-timeout", "90s"})
	noArgs(t, l.Argv, "--continue")
	if l.Env["AGY_CLI_DISABLE_AUTO_UPDATE"] != "true" {
		t.Errorf("env = %v", l.Env)
	}
	config := filepath.Join(home, ".gemini", "config")
	mustFile(t, filepath.Join(config, "skills", "greet", "SKILL.md"), "Say hi.")
	mustFile(t, filepath.Join(config, "skills", "pdf", "SKILL.md"), "Read PDFs.")
	mustFile(t, filepath.Join(config, "rules", "style.md"), "Use short sentences.")
	settings := readAgySettings(t, home)
	if settings.ModelProvider != "gemini" || settings.Permissions != nil {
		t.Errorf("settings = %+v, want gemini and no deny rules", settings)
	}

	l, _ = prepare(t, agyHarness{}, Request{Prompt: "again", Continue: true})
	mustArgs(t, l.Argv, []string{"-p", "again"}, []string{"--continue"})

	l, home = prepare(t, agyHarness{}, judgeRequest())
	noArgs(t, l.Argv, "--dangerously-skip-permissions")
	mustFile(t, filepath.Join(home, ".gemini", "config", "AGENTS.md"), "You are a judge.")
	settings = readAgySettings(t, home)
	if settings.Permissions == nil || !slices.Contains(settings.Permissions.Deny, "command(*)") || !slices.Contains(settings.Permissions.Deny, "read_file(*)") {
		t.Errorf("settings = %+v, want every tool denied", settings)
	}
	if !strings.Contains(strings.Join(l.Notes, "\n"), "unverified") {
		t.Errorf("notes = %q, want judge mode marked unverified", l.Notes)
	}
}

func readAgySettings(t *testing.T, home string) agySettings {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s agySettings
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPrepareGenericContinue(t *testing.T) {
	g, err := newGeneric("aider", suite.Harness{Command: []string{"aider", "--yes", "--message", "{prompt}"}})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	_, err = g.Prepare(Binary{Path: "/bin/aider"}, &Request{Prompt: "again", Home: root, Continue: true})
	if !errors.Is(err, ErrNoContinue) {
		t.Errorf("continue without continue args: err = %v, want ErrNoContinue", err)
	}
	g, err = newGeneric("aider", suite.Harness{Command: []string{"aider", "--yes"}, Continue: []string{"--restore-chat-history"}})
	if err != nil {
		t.Fatal(err)
	}
	l, err := g.Prepare(Binary{Path: "/bin/aider"}, &Request{Prompt: "again", Home: root, Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/bin/aider", "--yes", "--restore-chat-history", "again"}; !slices.Equal(l.Argv, want) {
		t.Errorf("argv = %q, want %q", l.Argv, want)
	}
	l, err = g.Prepare(Binary{Path: "/bin/aider"}, &Request{Prompt: "go", Home: root})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/bin/aider", "--yes", "go"}; !slices.Equal(l.Argv, want) {
		t.Errorf("argv = %q, want %q", l.Argv, want)
	}
}
