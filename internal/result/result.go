// Package result defines what a suite run stores on disk and what reports
// read back.
package result

import (
	"time"

	"github.com/myoo-ai/eval/internal/trace"
)

// Run states. Only StatusOK runs are scored, the others keep their own
// counts in reports so failures of the environment never look like
// failures of the skill. A try that runs past a limit is the agent's
// failure, its run stays StatusOK with Limit set.
const (
	StatusOK      = "ok"
	StatusError   = "error"
	StatusSkipped = "skipped"
)

// Limits a try can exceed. Exceeding one fails the run and ends its tries.
const (
	LimitTimeout = "timeout"
	LimitTokens  = "tokens"
)

// Grade states. Error and NA grades are left out of scores.
const (
	GradePass  = "pass"
	GradeFail  = "fail"
	GradeError = "error"
	GradeNA    = "na"
)

// Results is one invocation of `myoo-eval run`, written as results.json.
type Results struct {
	Version    int                   `json:"version"`
	Suite      string                `json:"suite"`
	SuiteDir   string                `json:"suite_dir"`
	Started    time.Time             `json:"started"`
	Finished   time.Time             `json:"finished"`
	Arms       []string              `json:"arms"`
	Harnesses  []string              `json:"harnesses"`
	Margin     float64               `json:"margin"`
	Provenance map[string]Provenance `json:"provenance"`
	ArmInfo    map[string]Arm        `json:"arm_info"`
	Cases      []Case                `json:"cases"`
	Runs       []Run                 `json:"runs"`
	CostUSD    float64               `json:"cost_usd"`
	Partial    string                `json:"partial,omitempty"`
	Sandbox    string                `json:"sandbox"`
	Tool       string                `json:"tool_version"`
}

// Provenance pins what produced the runs of one harness. Compare refuses
// to diff results whose provenance differs unless asked to.
type Provenance struct {
	Harness   string `json:"harness"`
	Binary    string `json:"binary"`
	Version   string `json:"version"`
	BinarySHA string `json:"binary_sha"`
	Model     string `json:"model,omitempty"`
	Judge     string `json:"judge,omitempty"`
}

// Arm describes what one arm installed.
type Arm struct {
	Name   string   `json:"name"`
	Hash   string   `json:"hash"`
	Skills []string `json:"skills"`
	Note   string   `json:"note,omitempty"`
}

// Case is the part of a case definition reports need.
type Case struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Tags       []string `json:"tags,omitempty"`
	Skills     []string `json:"skills,omitempty"`
	Expect     []string `json:"expect,omitempty"`
	Acceptable []string `json:"acceptable,omitempty"`
	Query      string   `json:"query,omitempty"`
	Hash       string   `json:"hash"`
}

// Run is one agent run of one case in one arm on one harness.
type Run struct {
	ID          string    `json:"id"`
	Case        string    `json:"case"`
	Harness     string    `json:"harness"`
	Arm         string    `json:"arm"`
	Index       int       `json:"index"`
	Model       string    `json:"model,omitempty"`
	Status      string    `json:"status"`
	Error       string    `json:"error,omitempty"`
	Started     time.Time `json:"started"`
	Seconds     float64   `json:"seconds"`
	Fingerprint string    `json:"fingerprint"`
	Dir         string    `json:"dir"`

	Usage     trace.Usage `json:"usage"`
	Turns     int         `json:"turns"`
	ToolCalls int         `json:"tool_calls"`
	// Tries holds one entry per prompt the agent answered, the case prompt
	// first and a retry prompt after each failed try.
	Tries []Try `json:"tries,omitempty"`
	// Limit is the limit that ended the last try, empty when none did.
	Limit string `json:"limit,omitempty"`
	// Lines counts the diff between the original and the final workspace.
	Lines     Lines    `json:"lines"`
	Skills    []string `json:"skills,omitempty"`
	Visible   []string `json:"visible_skills,omitempty"`
	Commands  int      `json:"commands"`
	Unmatched int      `json:"unmatched_commands"`
	Denied    []string `json:"denied_hosts,omitempty"`
	Changed   []string `json:"changed_files,omitempty"`
	Awareness []string `json:"awareness,omitempty"`

	Grades []Grade `json:"grades"`
	// Score is the weighted share of passed graders, over every scored
	// dimension except trigger. Pass is true when all of them passed.
	Score      float64            `json:"score"`
	Pass       bool               `json:"pass"`
	Dimensions map[string]float64 `json:"dimensions,omitempty"`
}

// Try is one prompt the agent answered and the grades its result got.
type Try struct {
	Seconds   float64     `json:"seconds"`
	Usage     trace.Usage `json:"usage"`
	Turns     int         `json:"turns"`
	ToolCalls int         `json:"tool_calls"`
	Score     float64     `json:"score"`
	Pass      bool        `json:"pass"`
	Limit     string      `json:"limit,omitempty"`
}

// Lines is the size of a workspace diff.
type Lines struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
	Files   int `json:"files"`
}

// Changed is the number of added and removed lines.
func (l Lines) Changed() int { return l.Added + l.Removed }

// PassedOnTry returns the 1-based try that passed, or 0 when none did.
func (r *Run) PassedOnTry() int {
	for i, t := range r.Tries {
		if t.Pass {
			return i + 1
		}
	}
	return 0
}

// Grade is the outcome of one grader on one run.
type Grade struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	Dimension string  `json:"dimension"`
	Status    string  `json:"status"`
	Weight    float64 `json:"weight"`
	Detail    string  `json:"detail,omitempty"`
}

// Scored reports whether the run counts toward scores.
func (r *Run) Scored() bool { return r.Status == StatusOK }

// Outcome returns the score of the outcome dimension, which decides
// whether a skill helps, and false when the run has no outcome grades.
func (r *Run) Outcome() (float64, bool) {
	v, ok := r.Dimensions["outcome"]
	return v, ok
}
