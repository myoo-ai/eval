// Package harness adapts coding-agent CLIs to one launch and trace format.
package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/skillset"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

// Request describes one agent launch. Paths are inside the run root.
type Request struct {
	Prompt   string
	Model    string
	Home     string
	Work     string
	Tmp      string
	Plugins  []string
	Skills   []string
	Agents   []string
	Rules    []string
	MaxTurns int
	Timeout  time.Duration
	Args     []string

	// In judge mode the agent answers from its prompt alone. It gets a
	// custom system prompt and nothing else to work with.
	System  string
	NoTools bool

	// Continue sends Prompt into the most recent session stored under
	// Home instead of starting a new one.
	Continue bool
}

// Launch is how the runner starts the harness for a Request.
type Launch struct {
	Argv []string
	Env  map[string]string
	// Notes record what the harness could not honor, such as rules on a
	// harness without rules.
	Notes []string
}

// Binary is the harness executable found on the host.
type Binary struct {
	Path    string
	Version string
	SHA     string
	// Read lists host directories the sandbox must let the harness read.
	Read []string
	// Dirs go on the sandboxed PATH, for an interpreter such as bun that a
	// script harness starts through #!/usr/bin/env.
	Dirs []string
}

// Harness is one supported coding-agent CLI.
type Harness interface {
	Name() string
	// DefaultModel is the model a run uses when the suite names none. An
	// empty string leaves the choice to the harness's own configuration.
	DefaultModel() string
	Locate(ctx context.Context) (Binary, error)
	// Hosts lists the API hosts the model needs, for the proxy allowlist.
	Hosts(model string) []string
	// Credentials returns environment variables that authenticate the
	// harness, obtained on the host. Their values are secrets.
	Credentials(ctx context.Context, model string) (map[string]string, error)
	Prepare(bin Binary, req *Request) (*Launch, error)
	NewParser() Parser
}

// Parser turns harness output lines into a trace while the run goes on.
type Parser interface {
	Feed(line []byte, at time.Time)
	Trace() *trace.Trace
}

// ErrNoContinue is wrapped by Prepare when a Request asks to continue a
// session on a harness that cannot do that.
var ErrNoContinue = errors.New("harness cannot continue a session")

// Builtin names.
const (
	Omp         = "omp"
	Claude      = "claude"
	Pi          = "pi"
	Codex       = "codex"
	Antigravity = "antigravity"
)

// Builtins lists the built-in harnesses in the order the judge picks one.
var Builtins = []string{Omp, Claude, Pi, Codex, Antigravity}

// builtins maps each built-in name to its adapter.
var builtins = map[string]Harness{
	Omp:         ompHarness{},
	Claude:      claudeHarness{},
	Pi:          piHarness{},
	Codex:       codexHarness{},
	Antigravity: agyHarness{},
}

// binaries names the executables whose name differs from the harness.
var binaries = map[string]string{Antigravity: "agy"}

// Get returns the named harness, a built-in or one defined in the suite.
func Get(name string, custom map[string]suite.Harness) (Harness, error) {
	if def, ok := custom[name]; ok {
		return newGeneric(name, def)
	}
	if h, ok := builtins[name]; ok {
		return h, nil
	}
	return nil, fmt.Errorf("unknown harness %q, the built-ins are %s, others need a harness entry in eval.yml", name, strings.Join(Builtins, ", "))
}

// Installed lists built-in harnesses whose binary is on PATH, in the order
// of Builtins.
func Installed() []string {
	var out []string
	for _, name := range Builtins {
		bin := name
		if b, ok := binaries[name]; ok {
			bin = b
		}
		if _, err := exec.LookPath(bin); err == nil {
			out = append(out, name)
		}
	}
	return out
}

func locate(ctx context.Context, name string, versionArgs ...string) (Binary, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		return Binary{}, fmt.Errorf("harness %s is not on PATH: %w", name, err)
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return Binary{}, fmt.Errorf("resolve %s: %w", p, err)
	}
	b := Binary{Path: resolved, Read: []string{filepath.Dir(resolved)}}
	if err := b.addInterpreter(resolved); err != nil {
		return Binary{}, err
	}
	if b.SHA, err = fileSHA(resolved); err != nil {
		return Binary{}, err
	}
	if len(versionArgs) > 0 {
		vctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(vctx, resolved, versionArgs...).Output()
		if err != nil {
			return Binary{}, fmt.Errorf("%s %s: %w", resolved, strings.Join(versionArgs, " "), err)
		}
		b.Version = strings.TrimSpace(string(out))
	}
	return b, nil
}

// addInterpreter makes the interpreter of a script reachable in the
// sandbox. A package manager installs a harness such as omp as a script
// whose interpreter lives outside the system directories.
func (b *Binary) addInterpreter(script string) error {
	f, err := os.Open(script)
	if err != nil {
		return fmt.Errorf("read %s: %w", script, err)
	}
	defer f.Close()
	head := make([]byte, 256)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read %s: %w", script, err)
	}
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	fields := strings.Fields(strings.TrimPrefix(line, "#!"))
	if !strings.HasPrefix(line, "#!") || len(fields) == 0 {
		return nil
	}
	interp := fields[0]
	if filepath.Base(interp) == "env" {
		args := slices.DeleteFunc(fields[1:], func(a string) bool { return strings.HasPrefix(a, "-") })
		if len(args) == 0 {
			return nil
		}
		if interp, err = exec.LookPath(args[0]); err != nil {
			return fmt.Errorf("%s needs %s, which is not on PATH: %w", script, args[0], err)
		}
		b.Dirs = append(b.Dirs, filepath.Dir(interp))
	}
	b.Read = append(b.Read, filepath.Dir(interp))
	if real, err := filepath.EvalSymlinks(interp); err == nil {
		b.Read = append(b.Read, filepath.Dir(real))
	}
	return nil
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// underHome returns the top-level directory of p inside the user's home,
// such as ~/.bun for ~/.bun/bin/omp. Tools installed by a package manager
// load files from beside their binary, so the sandbox needs the whole tree.
func underHome(p string) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	rel, err := filepath.Rel(home, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	top, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	return filepath.Join(home, top), true
}

func firstEnv(names ...string) (string, string, bool) {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return n, v, true
		}
	}
	return "", "", false
}

// copyInto copies installed files into a harness config directory of the
// run, so every run starts from an identical copy.
func copyInto(dir string, paths []string) error {
	for _, p := range paths {
		target := filepath.Join(dir, filepath.Base(p))
		if err := skillset.CopyTree(p, target, nil); err != nil {
			return fmt.Errorf("install %s into %s: %w", p, dir, err)
		}
	}
	return nil
}

// pluginParts are the plugin entries besides skills/ that a harness without
// plugin support leaves out.
var pluginParts = []string{"agents", "commands", "hooks", ".mcp.json", "mcp.json", ".lsp.json", "rules", "output-styles"}

// pluginSkills returns the skill directories inside plugins, for harnesses
// that load skills but not plugins, plus a note per plugin naming the
// parts the harness leaves out.
func pluginSkills(harness string, plugins []string) ([]string, []string, error) {
	var skills, notes []string
	for _, p := range plugins {
		entries, err := os.ReadDir(filepath.Join(p, "skills"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("read plugin %s: %w", p, err)
		}
		for _, e := range entries {
			if e.IsDir() {
				skills = append(skills, filepath.Join(p, "skills", e.Name()))
			}
		}
		var left []string
		for _, part := range pluginParts {
			if _, err := os.Stat(filepath.Join(p, part)); err == nil {
				left = append(left, part)
			}
		}
		if len(left) > 0 {
			notes = append(notes, fmt.Sprintf("%s loads only the skills of plugin %s, its %s were not installed", harness, filepath.Base(p), strings.Join(left, ", ")))
		}
	}
	return skills, notes, nil
}

// installSkills copies the skills of the arm and of its plugins into dir.
func installSkills(harness, dir string, req *Request) ([]string, error) {
	fromPlugins, notes, err := pluginSkills(harness, req.Plugins)
	if err != nil {
		return nil, err
	}
	return notes, copyInto(dir, slices.Concat(req.Skills, fromPlugins))
}

// installArm sets up an arm for a harness without sub-agents. Skills go
// into skillsDir and the rules are joined into rulesFile.
func installArm(harness, skillsDir, rulesFile string, req *Request) ([]string, error) {
	notes, err := installSkills(harness, skillsDir, req)
	if err != nil {
		return nil, err
	}
	if err := writeRules(rulesFile, req.Rules); err != nil {
		return nil, err
	}
	if len(req.Agents) > 0 {
		notes = append(notes, harness+" has no sub-agents, the arm's agents were not installed")
	}
	return notes, nil
}

// writeRules joins rule files into the one global instructions file of a
// harness that reads a single file.
func writeRules(path string, rules []string) error {
	if len(rules) == 0 {
		return nil
	}
	var b strings.Builder
	for _, r := range rules {
		data, err := os.ReadFile(r)
		if err != nil {
			return fmt.Errorf("read rule %s: %w", r, err)
		}
		b.Write(bytes.TrimSpace(data))
		b.WriteString("\n\n")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("write rules: %w", err)
	}
	return nil
}
