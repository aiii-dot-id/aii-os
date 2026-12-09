//go:build unix && scopedecideseams

package main

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const seamVar = "AII_SCOPEDECIDE_SEAM"

func seams() []string { return strings.Split(os.Getenv(seamVar), ",") }

func seamOn(name string) bool {
	for _, s := range seams() {
		if s == name {
			fmt.Fprintf(os.Stderr, "scopedecide: planted: %s\n", name)
			return true
		}
	}
	return false
}

func seamValue(name string) string {
	for _, s := range seams() {
		if v, ok := strings.CutPrefix(s, name+"="); ok {
			fmt.Fprintf(os.Stderr, "scopedecide: planted: %s=%s\n", name, v)
			return v
		}
	}
	return ""
}

func seamLookup(name string) (string, bool) {
	for _, s := range seams() {
		if v, ok := strings.CutPrefix(s, name+"="); ok {
			fmt.Fprintf(os.Stderr, "scopedecide: planted: %s=%s\n", name, v)
			return v, true
		}
	}
	return "", false
}

func seamLog(line string) {
	p := os.Getenv("AII_SCOPEDECIDE_SEAM_LOG")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func plantSwap(parent int, name, kind string) {
	if err := unix.Renameat(parent, name, parent, name+".moved"); err != nil {
		return
	}
	if kind == "move" {
		return
	}
	if err := unix.Mkdirat(parent, name, 0o755); err != nil {
		return
	}
	if kind == "holding-a-file" {
		if fd, err := unix.Openat(parent, name+"/kept", unix.O_CREAT|unix.O_WRONLY|unix.O_EXCL, 0o600); err == nil {
			unix.Write(fd, []byte("kept\n"))
			unix.Close(fd)
		}
	}
}
