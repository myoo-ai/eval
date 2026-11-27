// Package skillset finds the skills, agents and rules a suite installs and
// stages copies of them for one arm of an eval.
package skillset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/myoo-ai/eval/internal/suite"
)

// Skill is one directory with a SKILL.md.
type Skill struct {
	Name        string `json:"name"`
	DirName     string `json:"dir"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Bytes       int    `json:"bytes"`
	Lines       int    `json:"lines"`
	// ManualOnly marks a skill with disable-model-invocation set, which only
	// the user can invoke and no request loads on its own.
	ManualOnly bool `json:"manual_only,omitempty"`
	// FrontmatterErr is set when the SKILL.md frontmatter does not parse.
	FrontmatterErr string `json:"frontmatter_error,omitempty"`
}

// Set is everything one arm installs.
type Set struct {
	Plugin     string   `json:"plugin,omitempty"`
	PluginName string   `json:"plugin_name,omitempty"`
	Skills     []Skill  `json:"skills"`
	Loose      []string `json:"loose_skills,omitempty"`
	Agents     []string `json:"agents,omitempty"`
	Rules      []string `json:"rules,omitempty"`
	Hash       string   `json:"hash"`
}

// DefaultExclude keeps eval files and repository noise out of the copies
// the agent sees.
var DefaultExclude = []string{"**/evals", "**/.git", "**/__pycache__", "**/.DS_Store", "**/node_modules", "**/.ruff_cache"}

// pluginEntries are the paths of a plugin root that harnesses load.
var pluginEntries = []string{".claude-plugin", "plugin.json", "skills", "agents", "commands", "hooks", ".mcp.json", "mcp.json", ".lsp.json", "rules", "output-styles"}

// Discover reads an install spec without copying anything. Relative paths
// resolve against base.
func Discover(base string, in suite.Install) (*Set, error) {
	s := &Set{}
	if in.Plugin != "" {
		dir := abs(base, in.Plugin)
		name, err := pluginName(dir)
		if err != nil {
			return nil, err
		}
		s.Plugin, s.PluginName = dir, name
		skills, err := findSkills(filepath.Join(dir, "skills"))
		if err != nil {
			return nil, err
		}
		s.Skills = append(s.Skills, skills...)
	}
	for _, p := range in.Skills {
		skills, err := findSkills(abs(base, p))
		if err != nil {
			return nil, err
		}
		for _, sk := range skills {
			s.Loose = append(s.Loose, sk.Path)
		}
		s.Skills = append(s.Skills, skills...)
	}
	var err error
	if s.Agents, err = listFiles(base, in.Agents, ".md"); err != nil {
		return nil, err
	}
	if s.Rules, err = listFiles(base, in.Rules, ".md", ".mdc"); err != nil {
		return nil, err
	}
	return s, nil
}

// Names lists the skill names in the set.
func (s *Set) Names() []string {
	names := make([]string, 0, len(s.Skills))
	for _, sk := range s.Skills {
		names = append(names, sk.Name)
	}
	return names
}

// ManualOnly lists the skills that only the user can invoke.
func (s *Set) ManualOnly() []string {
	var names []string
	for _, sk := range s.Skills {
		if sk.ManualOnly {
			names = append(names, sk.Name)
		}
	}
	return names
}

// Find returns the skill with the given name.
func (s *Set) Find(name string) (Skill, bool) {
	for _, sk := range s.Skills {
		if sk.Name == name || sk.DirName == name {
			return sk, true
		}
	}
	return Skill{}, false
}

// Empty reports whether the set installs nothing.
func (s *Set) Empty() bool {
	return s.Plugin == "" && len(s.Loose) == 0 && len(s.Agents) == 0 && len(s.Rules) == 0
}

func abs(base, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

func pluginName(dir string) (string, error) {
	for _, m := range []string{filepath.Join(dir, ".claude-plugin", "plugin.json"), filepath.Join(dir, "plugin.json")} {
		data, err := os.ReadFile(m)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read plugin manifest %s: %w", m, err)
		}
		var manifest struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &manifest); err != nil {
			return "", fmt.Errorf("parse plugin manifest %s: %w", m, err)
		}
		if manifest.Name != "" {
			return manifest.Name, nil
		}
	}
	if _, err := os.Stat(dir); err != nil {
		return "", fmt.Errorf("plugin %s: %w", dir, err)
	}
	return filepath.Base(dir), nil
}

// findSkills accepts a skill directory or a directory of skill directories.
func findSkills(dir string) ([]Skill, error) {
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil {
		sk, err := ReadSkill(dir)
		if err != nil {
			return nil, err
		}
		return []Skill{sk}, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list skills in %s: %w", dir, err)
	}
	var out []Skill
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if _, err := os.Stat(filepath.Join(p, "SKILL.md")); err != nil {
			continue
		}
		sk, err := ReadSkill(p)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, nil
}

// ReadSkill parses the SKILL.md in dir.
func ReadSkill(dir string) (Skill, error) {
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return Skill{}, fmt.Errorf("read skill %s: %w", dir, err)
	}
	sk := Skill{Name: filepath.Base(dir), DirName: filepath.Base(dir), Path: dir, Bytes: len(data), Lines: bytes.Count(data, []byte("\n")) + 1}
	fm, _, ok := splitFrontmatter(data)
	if !ok {
		sk.FrontmatterErr = "no frontmatter between --- lines"
		return sk, nil
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		Manual      bool   `yaml:"disable-model-invocation"`
	}
	if err := yaml.Unmarshal(fm, &meta); err != nil {
		sk.FrontmatterErr = err.Error()
		return sk, nil
	}
	if meta.Name != "" {
		sk.Name = meta.Name
	}
	sk.Description = strings.TrimSpace(meta.Description)
	sk.ManualOnly = meta.Manual
	return sk, nil
}

// Body returns SKILL.md without its frontmatter.
func (sk Skill) Body() (string, error) {
	data, err := os.ReadFile(filepath.Join(sk.Path, "SKILL.md"))
	if err != nil {
		return "", fmt.Errorf("read skill %s: %w", sk.Path, err)
	}
	if _, body, ok := splitFrontmatter(data); ok {
		return string(body), nil
	}
	return string(data), nil
}

// splitFrontmatter separates the YAML between the leading --- lines from
// the markdown after the closing --- line.
func splitFrontmatter(data []byte) (fm, body []byte, ok bool) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if !bytes.HasPrefix(data, []byte("---")) {
		return nil, nil, false
	}
	rest := data[3:]
	nl := bytes.IndexByte(rest, '\n')
	if nl < 0 {
		return nil, nil, false
	}
	rest = rest[nl+1:]
	end := bytes.Index(rest, []byte("\n---"))
	if end < 0 {
		return nil, nil, false
	}
	fm = rest[:end+1]
	body = rest[end+4:]
	if i := bytes.IndexByte(body, '\n'); i >= 0 {
		body = body[i+1:]
	} else {
		body = nil
	}
	return fm, body, true
}

func listFiles(base string, paths []string, exts ...string) ([]string, error) {
	var out []string
	for _, p := range paths {
		p = abs(base, p)
		st, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("install path %s: %w", p, err)
		}
		if !st.IsDir() {
			out = append(out, p)
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", p, err)
		}
		for _, e := range entries {
			if !e.IsDir() && slices.Contains(exts, filepath.Ext(e.Name())) {
				out = append(out, filepath.Join(p, e.Name()))
			}
		}
	}
	return out, nil
}
