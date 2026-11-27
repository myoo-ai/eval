//go:build !darwin && !linux

package run

import "io"

// terminalWidth falls back to a common width where no ioctl is available.
func terminalWidth(io.Writer) int { return defaultWidth }
