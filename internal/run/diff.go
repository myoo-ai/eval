package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/myoo-ai/eval/internal/result"
)

// maxDiff bounds the diff text kept for graders and the results, in
// bytes. Line counts cover the whole diff.
const maxDiff = 4 << 20

// workspaceDiff runs diff -ruN on the original and modified directories
// under dir. Paths in the output start with original/ and modified/.
func workspaceDiff(ctx context.Context, dir string) (string, result.Lines, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "diff", "-ruN", OriginalDir, ModifiedDir)
	cmd.Dir = dir
	out := &lineCounter{}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	err := cmd.Run()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 1 {
		err = nil
	}
	if err != nil {
		return "", result.Lines{}, fmt.Errorf("diff workspaces: %w: %s", err, clipText(stderr.String(), 300))
	}
	out.flush()
	return out.text.String(), out.lines, nil
}

// lineCounter keeps the start of a unified diff and counts its added and
// removed lines and its files.
type lineCounter struct {
	text    bytes.Buffer
	partial []byte
	lines   result.Lines
}

func (c *lineCounter) Write(p []byte) (int, error) {
	if room := maxDiff - c.text.Len(); room > 0 {
		c.text.Write(p[:min(room, len(p))])
	}
	data := append(c.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		c.count(data[:i])
		data = data[i+1:]
	}
	c.partial = append(c.partial[:0], data...)
	return len(p), nil
}

func (c *lineCounter) flush() {
	if len(c.partial) > 0 {
		c.count(c.partial)
		c.partial = nil
	}
}

func (c *lineCounter) count(line []byte) {
	switch {
	case bytes.HasPrefix(line, []byte("+++ ")), bytes.HasPrefix(line, []byte("Binary files ")):
		c.lines.Files++
	case bytes.HasPrefix(line, []byte("--- ")):
	case bytes.HasPrefix(line, []byte("+")):
		c.lines.Added++
	case bytes.HasPrefix(line, []byte("-")):
		c.lines.Removed++
	}
}
