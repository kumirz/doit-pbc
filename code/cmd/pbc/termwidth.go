package main

import (
	"os"
	"strconv"
)

// columnsEnv reads COLUMNS, or 0 when it is unset or not a number.
func columnsEnv() int {
	n, err := strconv.Atoi(os.Getenv("COLUMNS"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}
