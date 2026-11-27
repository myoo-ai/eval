package skillset

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/myoo-ai/eval/internal/suite"
)

// FromGit exports the install paths of in as they were at ref and
// discovers the set in that export. It lets an arm compare the working
// tree with an earlier version of the same skills.
func FromGit(ctx context.Context, base string, in suite.Install, ref, dst string) (*Set, error) {
	top, err := gitOutput(ctx, base, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("arm ref:%s needs %s inside a git repository: %w", ref, base, err)
	}
	top = strings.TrimSpace(top)
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return nil, fmt.Errorf("resolve repository %s: %w", top, err)
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", base, err)
	}
	var paths []string
	for _, p := range installPaths(in) {
		rel, err := filepath.Rel(top, abs(realBase, p))
		if err != nil || strings.HasPrefix(rel, "..") {
			return nil, fmt.Errorf("install path %s is outside the repository %s", p, top)
		}
		paths = append(paths, filepath.ToSlash(rel))
	}
	tree := filepath.Join(dst, "tree")
	if len(paths) > 0 {
		args := append([]string{"archive", "--format=tar", ref, "--"}, paths...)
		out, err := gitBytes(ctx, top, args...)
		if err != nil {
			return nil, fmt.Errorf("export %s at %s: %w", strings.Join(paths, ", "), ref, err)
		}
		if err := untar(out, tree); err != nil {
			return nil, err
		}
	}
	relBase, err := filepath.Rel(top, realBase)
	if err != nil {
		return nil, fmt.Errorf("locate %s in %s: %w", realBase, top, err)
	}
	return Discover(filepath.Join(tree, relBase), in)
}

func installPaths(in suite.Install) []string {
	var out []string
	if in.Plugin != "" {
		out = append(out, in.Plugin)
	}
	out = append(out, in.Skills...)
	out = append(out, in.Agents...)
	return append(out, in.Rules...)
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitBytes(ctx, dir, args...)
	return string(out), err
}

func gitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func untar(data []byte, dst string) error {
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read git archive: %w", err)
		}
		name := filepath.Clean(filepath.FromSlash(hdr.Name))
		if filepath.IsAbs(name) || strings.HasPrefix(name, "..") {
			return fmt.Errorf("git archive entry %q escapes the export directory", hdr.Name)
		}
		target := filepath.Join(dst, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("extract %s: %w", target, err)
			}
		case tar.TypeReg:
			if err := writeEntry(tr, target, hdr.FileInfo().Mode().Perm()); err != nil {
				return err
			}
		}
	}
}

func writeEntry(r io.Reader, target string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("extract %s: %w", target, err)
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o200)
	if err != nil {
		return fmt.Errorf("extract %s: %w", target, err)
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return fmt.Errorf("extract %s: %w", target, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("extract %s: %w", target, err)
	}
	return nil
}
