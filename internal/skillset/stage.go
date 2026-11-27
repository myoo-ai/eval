package skillset

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/myoo-ai/eval/internal/suite"
)

// Stage copies the set into dst and returns the copy. Skills named in drop
// are left out (by name or directory name), and paths matching an exclude
// glob, relative to each copied root, are skipped. The copy gets a content
// hash, so two arms with equal contents hash the same.
func (s *Set) Stage(dst string, drop, exclude []string) (*Set, error) {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return nil, fmt.Errorf("stage %s: %w", dst, err)
	}
	dropped := func(sk Skill) bool {
		return slices.Contains(drop, sk.Name) || slices.Contains(drop, sk.DirName)
	}
	out := &Set{PluginName: s.PluginName}
	if s.Plugin != "" {
		out.Plugin = filepath.Join(dst, "plugin", safeName(s.PluginName))
		for _, entry := range pluginEntries {
			src := filepath.Join(s.Plugin, entry)
			if _, err := os.Lstat(src); err != nil {
				continue
			}
			skip := func(rel string) bool {
				if matchAny(exclude, filepath.ToSlash(filepath.Join(entry, rel))) {
					return true
				}
				return entry == "skills" && droppedSkillDir(s, rel, dropped)
			}
			if err := copyTree(src, filepath.Join(out.Plugin, entry), skip); err != nil {
				return nil, err
			}
		}
	}
	for _, dir := range s.Loose {
		sk, ok := s.skillAt(dir)
		if ok && dropped(sk) {
			continue
		}
		target := filepath.Join(dst, "skills", filepath.Base(dir))
		if err := copyTree(dir, target, func(rel string) bool { return matchAny(exclude, filepath.ToSlash(rel)) }); err != nil {
			return nil, err
		}
		out.Loose = append(out.Loose, target)
	}
	var err error
	if out.Agents, err = copyFiles(s.Agents, filepath.Join(dst, "agents")); err != nil {
		return nil, err
	}
	if out.Rules, err = copyFiles(s.Rules, filepath.Join(dst, "rules")); err != nil {
		return nil, err
	}
	if err := out.rediscover(); err != nil {
		return nil, err
	}
	if out.Hash, err = HashTree(dst); err != nil {
		return nil, err
	}
	return out, nil
}

func droppedSkillDir(s *Set, rel string, dropped func(Skill) bool) bool {
	top, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	for _, sk := range s.Skills {
		if sk.DirName == top && filepath.Dir(sk.Path) == filepath.Join(s.Plugin, "skills") && dropped(sk) {
			return true
		}
	}
	return false
}

func (s *Set) skillAt(dir string) (Skill, bool) {
	for _, sk := range s.Skills {
		if sk.Path == dir {
			return sk, true
		}
	}
	return Skill{}, false
}

func (s *Set) rediscover() error {
	s.Skills = nil
	if s.Plugin != "" {
		skills, err := findSkills(filepath.Join(s.Plugin, "skills"))
		if err != nil {
			return err
		}
		s.Skills = append(s.Skills, skills...)
	}
	for _, dir := range s.Loose {
		sk, err := ReadSkill(dir)
		if err != nil {
			return err
		}
		s.Skills = append(s.Skills, sk)
	}
	return nil
}

func safeName(name string) string {
	if name == "" {
		return "plugin"
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' {
			return '-'
		}
		return r
	}, name)
}

func matchAny(globs []string, rel string) bool {
	return slices.ContainsFunc(globs, func(g string) bool { return suite.MatchGlob(g, rel) })
}

// copyTree copies regular files and directories. Symlinks are copied as
// the files they point to when those stay inside src, and skipped when
// they point outside, so a skill cannot pull host files into the sandbox.
func copyTree(src, dst string, skip func(rel string) bool) error {
	root, err := filepath.EvalSymlinks(src)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", src, err)
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel != "." && skip(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			return copyLink(root, p, target)
		case d.Type().IsRegular():
			return copyFile(p, target)
		}
		return nil
	})
}

func copyLink(root, p, target string) error {
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		// A dangling link has nothing to copy, and its target may not exist
		// on this machine at all.
		return nil
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return fmt.Errorf("stat %s: %w", resolved, err)
	}
	if st.IsDir() {
		return copyTree(resolved, target, func(string) bool { return false })
	}
	return copyFile(resolved, target)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return writeEntry(in, dst, st.Mode().Perm())
}

// CopyTree copies src into dst, skipping paths for which skip returns
// true. It is used for case workspaces.
func CopyTree(src, dst string, skip func(rel string) bool) error {
	if skip == nil {
		skip = func(string) bool { return false }
	}
	return copyTree(src, dst, skip)
}

func copyFiles(files []string, dir string) ([]string, error) {
	var out []string
	for _, f := range files {
		target := filepath.Join(dir, filepath.Base(f))
		if err := copyFile(f, target); err != nil {
			return nil, err
		}
		out = append(out, target)
	}
	return out, nil
}

// HashTree hashes the relative paths and contents of every regular file
// under root. It returns a short hex digest.
func HashTree(root string) (string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", root, err)
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00", filepath.ToSlash(rel))
		if err := hashFile(h, f); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

func hashFile(w io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("hash %s: %w", path, err)
	}
	defer f.Close()
	if _, err := io.Copy(w, f); err != nil {
		return fmt.Errorf("hash %s: %w", path, err)
	}
	return nil
}
