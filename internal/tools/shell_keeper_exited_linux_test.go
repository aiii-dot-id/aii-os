//go:build linux

package tools

import (
	"bytes"
	"os"
	"strconv"
)

func keeperHasExited(n int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(n) + "/stat")
	if err != nil {
		return false
	}
	name := bytes.LastIndexByte(stat, ')')
	if name < 0 {
		return false
	}
	f := bytes.Fields(stat[name+1:])
	return len(f) > 0 && string(f[0]) == "Z"
}
