// Package run executes a suite. It stages the arms, runs every case on
// every harness inside the sandbox, grades the runs and stores results.
package run

import (
	"io"

	"github.com/myoo-ai/eval/internal/sandbox"
	"github.com/myoo-ai/eval/internal/suite"
)

// Options select what to run and where results go. Harnesses and Arms
// are required, the caller resolves them from flags and the suite. Judge
// names the judge harness, empty picks the first ready built-in.
type Options struct {
	Judge      string
	JudgeModel string
	// Verbose prints each agent's tool calls, messages and grades as they
	// happen, besides the line per finished run.
	Verbose   bool
	Suite     *suite.Suite
	Cases     []string // case name globs, empty for all
	Tags      []string
	Harnesses []string
	Models    map[string]string // per harness, overriding the suite
	Arms      []string
	Runs      int
	Jobs      int
	MaxCost   float64
	Out       string
	Resume    bool
	Retry     bool // rerun runs that ended in error or timeout when resuming
	Failing   string
	Sandbox   sandbox.Kind
	Keep      bool
	Self      string
	Version   string
	Log       io.Writer
}
