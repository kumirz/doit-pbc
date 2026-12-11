//go:build darwin || linux

package main

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

// terminalWidth reports how many columns the terminal behind out has, or 0
// when out is not a terminal (a file, a pipe, a test buffer): then tables
// are never wrapped. COLUMNS, when set, wins.
func terminalWidth(out io.Writer) int {
	if n := columnsEnv(); n > 0 {
		return n
	}
	f, ok := out.(*os.File)
	if !ok {
		return 0
	}
	var ws struct{ rows, cols, x, y uint16 }
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return 0
	}
	return int(ws.cols)
}
