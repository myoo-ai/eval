//go:build !unix

package run

import "os/exec"

// killGroup has no process groups to end on this platform. Runs here use
// the unsafe none sandbox, which does not isolate the agent anyway.
func killGroup(*exec.Cmd) {}
