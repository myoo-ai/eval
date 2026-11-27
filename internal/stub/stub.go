// Package stub fakes command-line tools for agents under evaluation. The
// host runs a [Server] on a Unix socket in the run's bin directory, and the
// myoo-eval binary installed there under each stubbed name acts as the
// client, so fixture data never enters the sandbox.
package stub

import (
	"path/filepath"
	"regexp"
	"time"
)

const (
	socketName  = ".sock"
	mainName    = "myoo-eval"
	maxStdin    = 1 << 20
	maxRequest  = 4 << 20
	maxResponse = 64 << 20
)

// Response is what a stubbed command prints and exits with.
type Response struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
}

// Rule answers calls of one stubbed command.
type Rule struct {
	Args     *regexp.Regexp // matched against strings.Join(args, " "), nil matches any
	Stdin    *regexp.Regexp // matched against the stdin text, nil matches any
	Response Response
	Times    int // how many calls this rule answers, 0 for unlimited
}

// Call records one invocation of a stubbed command.
type Call struct {
	Time  time.Time `json:"time"`
	Name  string    `json:"name"`
	Args  []string  `json:"args"`
	Stdin string    `json:"stdin,omitempty"`
	Dir   string    `json:"dir,omitempty"`
	Rule  int       `json:"rule"` // index of the answering rule, -1 when none matched
	Exit  int       `json:"exit"`
}

type request struct {
	Name  string   `json:"name"`
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
	Dir   string   `json:"dir"`
}

// SocketPath is the stub server socket for a bin directory.
func SocketPath(binDir string) string {
	return filepath.Join(binDir, socketName)
}
