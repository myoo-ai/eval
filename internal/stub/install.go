package stub

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Install copies exe to binDir/<name> with mode 0755 for each name. It
// copies instead of hardlinking because the sandbox may write under binDir
// and a hardlink would let the agent modify the host's myoo-eval binary. An
// existing file at a destination is an error.
func Install(binDir string, names []string, exe string) error {
	for _, name := range names {
		if !validName(name) {
			return fmt.Errorf("install stub %q: invalid command name", name)
		}
		dst := filepath.Join(binDir, name)
		if err := copyExecutable(exe, dst); err != nil {
			return fmt.Errorf("install stub %s: %w", dst, err)
		}
	}
	return nil
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && name != socketName && name != mainName &&
		!strings.ContainsAny(name, `/\`) && !strings.ContainsRune(name, 0)
}

func copyExecutable(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { err = errors.Join(err, closeFile(in, src)) }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	defer func() { err = errors.Join(err, closeFile(out, dst)) }()
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy %s to %s: %w", src, dst, err)
	}
	if err := out.Chmod(0o755); err != nil {
		return fmt.Errorf("chmod %s: %w", dst, err)
	}
	return nil
}

func closeFile(f *os.File, path string) error {
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}
