// Package snapshot records the files of a workspace so a run's changes can
// be graded after the agent exits.
package snapshot

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// Snapshot maps slash-separated relative paths to content hashes. The .git
// directory is left out, its churn is not a change the agent made to the
// project.
type Snapshot map[string]string

// Changes lists paths that differ between two snapshots.
type Changes struct {
	Created  []string `json:"created,omitempty"`
	Modified []string `json:"modified,omitempty"`
	Deleted  []string `json:"deleted,omitempty"`
}

// Take hashes every regular file under root.
func Take(root string) (Snapshot, error) {
	s := Snapshot{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" && p != root {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		sum, err := hashFile(p)
		if err != nil {
			return err
		}
		s[filepath.ToSlash(rel)] = sum
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", root, err)
	}
	return s, nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Diff compares before with after.
func Diff(before, after Snapshot) Changes {
	var c Changes
	for p, sum := range after {
		old, ok := before[p]
		switch {
		case !ok:
			c.Created = append(c.Created, p)
		case old != sum:
			c.Modified = append(c.Modified, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			c.Deleted = append(c.Deleted, p)
		}
	}
	slices.Sort(c.Created)
	slices.Sort(c.Modified)
	slices.Sort(c.Deleted)
	return c
}

// All returns every changed path.
func (c Changes) All() []string {
	out := slices.Concat(c.Created, c.Modified, c.Deleted)
	slices.Sort(out)
	return out
}

// Contains reports whether p changed in any way.
func (c Changes) Contains(p string) bool {
	return slices.Contains(c.Created, p) || slices.Contains(c.Modified, p) || slices.Contains(c.Deleted, p)
}
