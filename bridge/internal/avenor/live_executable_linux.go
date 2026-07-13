//go:build linux

package avenor

import (
	"os"
	"strconv"
)

func verifyLiveExecutable(pid int, expected string) bool {
	live, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return false
	}
	want, err := os.Stat(expected)
	return err == nil && os.SameFile(live, want)
}
