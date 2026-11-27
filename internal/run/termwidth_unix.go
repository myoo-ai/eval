//go:build darwin || linux

package run

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

// terminalWidth asks the terminal behind w for its width in columns.
func terminalWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return defaultWidth
	}
	var ws struct{ rows, cols, x, y uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if errno != 0 || ws.cols == 0 {
		return defaultWidth
	}
	return int(ws.cols)
}
