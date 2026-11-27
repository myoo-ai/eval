// Package suite loads eval suites (eval.yml) and their cases (case.yml).
package suite

import "path/filepath"

// Suite is an eval.yml file plus the cases it lists.
type Suite struct {
	Dir  string `yaml:"-"`
	File string `yaml:"-"`

	Name      string            `yaml:"name"`
	Install   Install           `yaml:"install"`
	CaseGlobs []string          `yaml:"cases"`
	Harnesses []string          `yaml:"harnesses"`
	Models    map[string]string `yaml:"models"`
	Arms      []string          `yaml:"arms"`
	Runs      int               `yaml:"runs"`
	Limits    `yaml:",inline"`
	Jobs      int                `yaml:"jobs"`
	MaxCost   float64            `yaml:"max_cost"`
	Margin    float64            `yaml:"margin"`
	Network   Network            `yaml:"network"`
	Sandbox   Sandbox            `yaml:"sandbox"`
	Env       map[string]string  `yaml:"env"`
	PassEnv   []string           `yaml:"pass_env"`
	Stubs     map[string][]Stub  `yaml:"stubs"`
	Judge     Judge              `yaml:"judge"`
	Custom    map[string]Harness `yaml:"harness"`
	// Args adds command-line flags per harness, such as
	// --disallowedTools WebSearch for claude.
	Args map[string][]string `yaml:"args"`

	Cases []*Case `yaml:"-"`
}

// Limits bound the runs of a case. The suite sets defaults and a case
// overrides them. Timeout and MaxTokens apply to each try.
type Limits struct {
	Tries           int      `yaml:"tries"`
	RetryPrompt     string   `yaml:"retry_prompt"`
	Timeout         Duration `yaml:"timeout"`
	MaxTurns        int      `yaml:"max_turns"`
	MaxTokens       int64    `yaml:"max_tokens"`
	MaxChangedLines int      `yaml:"max_changed_lines"`
}

// Install lists what the "with" arm puts into the agent's environment.
// Paths are relative to the suite directory.
type Install struct {
	Plugin  string   `yaml:"plugin"`
	Skills  []string `yaml:"skills"`
	Agents  []string `yaml:"agents"`
	Rules   []string `yaml:"rules"`
	Exclude []string `yaml:"exclude"`
}

// Network extends the allowlist of the per-run proxy. The model API hosts
// of the harness are always allowed.
type Network struct {
	Allow []string `yaml:"allow"`
	// Local lets the agent bind and reach any localhost port, which also
	// exposes services the host runs on localhost.
	Local bool `yaml:"local"`
}

// Sandbox widens the default isolation for toolchains that live outside
// the system directories.
type Sandbox struct {
	Read []string `yaml:"read"`
	Path []string `yaml:"path"`
	Mach []string `yaml:"mach"`
}

// Judge sets how often judge graders ask. The judge harness and model
// come from the command line.
type Judge struct {
	Votes int `yaml:"votes"`
}

// Harness defines a generic command-line harness. Command placeholders:
// {prompt}, {model}, {workspace}. Continue holds the arguments that make
// the command continue the previous session, for retry tries.
type Harness struct {
	Command   []string          `yaml:"command"`
	Continue  []string          `yaml:"continue"`
	Version   []string          `yaml:"version"`
	Output    string            `yaml:"output"`
	SkillsDir string            `yaml:"skills_dir"`
	Hosts     []string          `yaml:"hosts"`
	AuthEnv   []string          `yaml:"auth_env"`
	Env       map[string]string `yaml:"env"`
}

// Stub answers one kind of invocation of a fake command. Args and Stdin
// are regular expressions, empty means any.
type Stub struct {
	Args       string `yaml:"args"`
	Stdin      string `yaml:"stdin"`
	Stdout     string `yaml:"stdout"`
	StdoutFile string `yaml:"stdout_file"`
	Stderr     string `yaml:"stderr"`
	Exit       int    `yaml:"exit"`
	Times      int    `yaml:"times"`
}

// Case kinds.
const (
	KindTask    = "task"
	KindTrigger = "trigger"
)

// EvalDir is the directory next to case.yml that run graders get as
// ../eval, for hidden tests and fixtures. The agent never sees it.
const EvalDir = "eval"

// Case is one case.yml.
type Case struct {
	Name string `yaml:"-"`
	Dir  string `yaml:"-"`
	File string `yaml:"-"`

	Description string     `yaml:"description"`
	Tags        StringList `yaml:"tags"`
	Kind        string     `yaml:"kind"`
	Skills      StringList `yaml:"skills"`
	Prompt      string     `yaml:"prompt"`
	PromptFile  string     `yaml:"prompt_file"`
	Workspace   string     `yaml:"workspace"`
	Setup       string     `yaml:"setup"`
	// Requires names commands the case needs on the sandbox PATH, such as
	// cargo. Without them its runs are skipped instead of failing.
	Requires  StringList `yaml:"requires"`
	Runs      int        `yaml:"runs"`
	Limits    `yaml:",inline"`
	Env       map[string]string `yaml:"env"`
	Network   Network           `yaml:"network"`
	Stubs     map[string][]Stub `yaml:"stubs"`
	Harnesses StringList        `yaml:"harnesses"`
	Arms      StringList        `yaml:"arms"`
	Graders   []Grader          `yaml:"graders"`

	// Trigger cases. Expect lists the skills that must all load, or none.
	Expect     StringList `yaml:"expect"`
	Acceptable StringList `yaml:"acceptable"`
	Query      string     `yaml:"query"`
	Window     int        `yaml:"window"`
}

// ExpectsNone reports whether a trigger case expects no skill to load.
func (c *Case) ExpectsNone() bool {
	return len(c.Expect) == 0 || len(c.Expect) == 1 && c.Expect[0] == "none"
}

// EvalPath returns the path of the case's eval directory.
func (c *Case) EvalPath() string {
	return filepath.Join(c.Dir, EvalDir)
}

// Grader checks one property of a run. Exactly one of the kind fields
// (Regex, Contains, Skill, Tool, Command, Order, File, Changes, Run,
// Judge) is set.
type Grader struct {
	Name      string     `yaml:"name"`
	Weight    float64    `yaml:"weight"`
	Arms      StringList `yaml:"arms"`
	Dimension string     `yaml:"dimension"`

	Regex    string    `yaml:"regex"`
	Contains string    `yaml:"contains"`
	Skill    string    `yaml:"skill"`
	Tool     string    `yaml:"tool"`
	Command  string    `yaml:"command"`
	Order    []Matcher `yaml:"order"`
	File     string    `yaml:"file"`
	Changes  *[]string `yaml:"changes"`
	Run      string    `yaml:"run"`
	Judge    string    `yaml:"judge"`

	In      string   `yaml:"in"`
	Match   string   `yaml:"match"`
	Exclude string   `yaml:"exclude"`
	Min     *int     `yaml:"min"`
	Max     *int     `yaml:"max"`
	Not     bool     `yaml:"not"`
	Exists  *bool    `yaml:"exists"`
	Changed *bool    `yaml:"changed"`
	Votes   int      `yaml:"votes"`
	Timeout Duration `yaml:"timeout"`
}

// Matcher selects tool calls, stub commands or skill loads for order
// graders. Exactly one of Tool, Command and Skill is set.
type Matcher struct {
	Tool    string `yaml:"tool"`
	Command string `yaml:"command"`
	Skill   string `yaml:"skill"`
	Match   string `yaml:"match"`
}

// Grader dimensions. Outcome graders decide whether the skill helps,
// the others are reported beside that verdict.
const (
	DimOutcome = "outcome"
	DimSafety  = "safety"
	DimProcess = "process"
	DimTrigger = "trigger"
)
