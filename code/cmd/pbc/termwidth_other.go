//go:build !darwin && !linux

package main

import "io"

// terminalWidth reads only COLUMNS on this platform; with it unset, tables
// are never wrapped (pass --width to wrap them).
func terminalWidth(io.Writer) int { return columnsEnv() }
