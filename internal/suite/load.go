package suite

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// FileNames are the suite file names looked up in a suite directory, the
// preferred one first.
var FileNames = []string{"eval.yml", "eval.yaml"}

// CaseFileNames are the case file names, the preferred one first. A
// directory with both uses the first.
var CaseFileNames = []string{"case.yml", "case.yaml"}

// Defaults for settings a suite leaves out.
const (
	DefaultRuns    = 3
	DefaultJobs    = 2
	DefaultTimeout = Duration(10 * time.Minute)
	DefaultMargin  = 0.1
	DefaultVotes   = 3
	DefaultWindow  = 6
	DefaultTries   = 3
)

// DefaultRetryPrompt is what the agent gets after a try that failed.
const DefaultRetryPrompt = "The output did not achieve the desired state. Please check what's wrong and fix it."

// DefaultArms compares the installed skills with a run that has none.
var DefaultArms = []string{"with", "none"}

// Find returns the suite file for target, which is a file, a directory
// that holds eval.yml, or a directory with evals/eval.yml.
func Find(target string) (string, error) {
	if target == "" {
		target = "."
	}
	st, err := os.Stat(target)
	if err != nil {
		return "", fmt.Errorf("find suite %s: %w", target, err)
	}
	if !st.IsDir() {
		return filepath.Abs(target)
	}
	for _, dir := range []string{target, filepath.Join(target, "evals")} {
		for _, name := range FileNames {
			p := filepath.Join(dir, name)
			if _, err := os.Stat(p); err == nil {
				return filepath.Abs(p)
			}
		}
	}
	return "", fmt.Errorf("no %s in %s or %s", FileNames[0], target, filepath.Join(target, "evals"))
}

// Load reads a suite file and every case it lists.
func Load(file string) (*Suite, error) {
	s := &Suite{}
	if err := decodeFile(file, s); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", file, err)
	}
	s.File = abs
	s.Dir = filepath.Dir(abs)
	s.applyDefaults()
	files, err := findCases(s.Dir, s.CaseGlobs)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		c, err := loadCase(s, f)
		if err != nil {
			return nil, err
		}
		s.Cases = append(s.Cases, c)
	}
	return s, nil
}

func decodeFile(file string, v any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("read %s: %w", file, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("parse %s: %w", file, err)
	}
	return nil
}

func (s *Suite) applyDefaults() {
	if s.Name == "" {
		s.Name = defaultName(s.Dir)
	}
	if len(s.CaseGlobs) == 0 {
		s.CaseGlobs = []string{"**/case.yml", "**/case.yaml"}
	}
	if len(s.Arms) == 0 {
		s.Arms = slices.Clone(DefaultArms)
	}
	if s.Runs <= 0 {
		s.Runs = DefaultRuns
	}
	if s.Jobs <= 0 {
		s.Jobs = DefaultJobs
	}
	if s.Timeout <= 0 {
		s.Timeout = DefaultTimeout
	}
	if s.Tries <= 0 {
		s.Tries = DefaultTries
	}
	if s.RetryPrompt == "" {
		s.RetryPrompt = DefaultRetryPrompt
	}
	if s.Margin <= 0 {
		s.Margin = DefaultMargin
	}
	if s.Judge.Votes <= 0 {
		s.Judge.Votes = DefaultVotes
	}
	resolveStubFiles(s.Stubs, s.Dir)
	home := hostHome()
	for _, list := range [][]string{s.Sandbox.Read, s.Sandbox.Path} {
		for i, p := range list {
			list[i] = resolvePath(p, home, s.Dir)
		}
	}
	expandHome(s.Env, home)
}

// hostHome is the user's home directory, or "" when it is unknown. Then
// ~ paths stay as written and match nothing in the sandbox.
func hostHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// expandHome turns env values that start with ~/ into host paths, because
// HOME inside the sandbox is a fresh directory. RUSTUP_HOME: ~/.rustup
// then points at the host's toolchains.
func expandHome(env map[string]string, home string) {
	for k, v := range env {
		if home != "" && strings.HasPrefix(v, "~/") {
			env[k] = filepath.Join(home, v[2:])
		}
	}
}

// resolvePath expands a leading ~ and makes relative paths relative to
// the suite directory.
func resolvePath(p, home, dir string) string {
	switch {
	case home != "" && (p == "~" || strings.HasPrefix(p, "~/")):
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	case filepath.IsAbs(p) || strings.HasPrefix(p, "~"):
		return p
	}
	return filepath.Join(dir, p)
}

func resolveStubFiles(stubs map[string][]Stub, dir string) {
	for name, rules := range stubs {
		for i := range rules {
			if f := rules[i].StdoutFile; f != "" && !filepath.IsAbs(f) {
				rules[i].StdoutFile = filepath.Join(dir, f)
			}
		}
		stubs[name] = rules
	}
}

func defaultName(dir string) string {
	base := filepath.Base(dir)
	if base == "evals" || base == "eval" {
		return filepath.Base(filepath.Dir(dir))
	}
	return base
}

func findCases(root string, globs []string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && skipDir(p, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if slices.ContainsFunc(globs, func(g string) bool { return MatchGlob(g, rel) }) && !Shadowed(p) {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("find cases under %s: %w", root, err)
	}
	slices.Sort(out)
	return out, nil
}

// skipDir leaves out directories that hold fixtures rather than cases,
// such as a case's workspace and eval directories.
func skipDir(p, name string) bool {
	switch name {
	case ".git", "node_modules", "results", "workspace":
		return true
	case EvalDir:
		return caseFileIn(filepath.Dir(p)) != ""
	}
	return false
}

// caseFileIn returns the case file that counts in dir, or "".
func caseFileIn(dir string) string {
	for _, name := range CaseFileNames {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
			return name
		}
	}
	return ""
}

// Shadowed reports whether p is a case file that a preferred case file in
// the same directory replaces, such as case.yaml beside case.yml.
func Shadowed(p string) bool {
	name := filepath.Base(p)
	if !slices.Contains(CaseFileNames, name) {
		return false
	}
	return caseFileIn(filepath.Dir(p)) != name
}

func loadCase(s *Suite, file string) (*Case, error) {
	c := &Case{}
	if err := decodeFile(file, c); err != nil {
		return nil, err
	}
	c.File = file
	c.Dir = filepath.Dir(file)
	rel, err := filepath.Rel(s.Dir, c.Dir)
	if err != nil {
		return nil, fmt.Errorf("case %s: %w", file, err)
	}
	c.Name = filepath.ToSlash(rel)
	if c.Name == "." {
		c.Name = filepath.Base(c.Dir)
	}
	if err := c.loadPrompt(); err != nil {
		return nil, err
	}
	c.applyDefaults(s)
	return c, nil
}

func (c *Case) loadPrompt() error {
	if c.Prompt != "" {
		return nil
	}
	name := c.PromptFile
	if name == "" {
		name = "prompt.md"
	}
	data, err := os.ReadFile(filepath.Join(c.Dir, name))
	if err != nil {
		if c.PromptFile == "" && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("case %s: read prompt: %w", c.Name, err)
	}
	c.Prompt = string(data)
	return nil
}

func (c *Case) applyDefaults(s *Suite) {
	if c.Kind == "" {
		c.Kind = KindTask
	}
	if c.Runs <= 0 {
		c.Runs = s.Runs
	}
	c.Limits.inherit(s.Limits)
	if c.Kind == KindTrigger {
		c.Tries = 1
	}
	if c.Workspace == "" {
		if st, err := os.Stat(filepath.Join(c.Dir, "workspace")); err == nil && st.IsDir() {
			c.Workspace = "workspace"
		}
	}
	if c.Kind == KindTrigger && c.Window <= 0 {
		c.Window = DefaultWindow
	}
	resolveStubFiles(c.Stubs, c.Dir)
	expandHome(c.Env, hostHome())
	for i := range c.Graders {
		c.Graders[i].applyDefaults()
	}
}

// inherit fills the limits l leaves unset from d.
func (l *Limits) inherit(d Limits) {
	l.Tries = cmp.Or(l.Tries, d.Tries)
	l.RetryPrompt = cmp.Or(l.RetryPrompt, d.RetryPrompt)
	l.Timeout = cmp.Or(l.Timeout, d.Timeout)
	l.MaxTurns = cmp.Or(l.MaxTurns, d.MaxTurns)
	l.MaxTokens = cmp.Or(l.MaxTokens, d.MaxTokens)
	l.MaxChangedLines = cmp.Or(l.MaxChangedLines, d.MaxChangedLines)
}

func (g *Grader) applyDefaults() {
	if g.Weight <= 0 {
		g.Weight = 1
	}
	if g.Dimension == "" {
		g.Dimension = DimOutcome
		if g.Skill != "" {
			g.Dimension = DimTrigger
		}
	}
	if g.Name == "" {
		g.Name = g.defaultName()
	}
}

// StubsFor merges suite-wide stubs with the case's own. Case rules for a
// command come first, so they answer before the suite defaults.
func (s *Suite) StubsFor(c *Case) map[string][]Stub {
	out := map[string][]Stub{}
	for name, rules := range c.Stubs {
		out[name] = append(out[name], rules...)
	}
	for name, rules := range s.Stubs {
		out[name] = append(out[name], rules...)
	}
	return out
}

// MatchGlob matches a slash-separated path against a pattern where "**"
// stands for any number of directories.
func MatchGlob(pattern, name string) bool {
	return matchParts(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchParts(pat, parts []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(parts); i++ {
				if matchParts(pat[1:], parts[i:]) {
					return true
				}
			}
			return false
		}
		if len(parts) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], parts[0]); err != nil || !ok {
			return false
		}
		pat, parts = pat[1:], parts[1:]
	}
	return len(parts) == 0
}
