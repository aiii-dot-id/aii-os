//go:build unix && handoverseams

package main

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const seamVar = "AII_HANDOVER_SEAM"

func seamLog(line string) {
	p := os.Getenv("AII_HANDOVER_SEAM_LOG")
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

func seams() []string { return strings.Split(os.Getenv(seamVar), ",") }

func seamOn(name string) bool {
	for _, s := range seams() {
		if s == name {
			fmt.Fprintf(os.Stderr, "wall: planted: %s\n", name)
			return true
		}
	}
	return false
}

func seamValue(name string) string {
	for _, s := range seams() {
		if v, ok := strings.CutPrefix(s, name+"="); ok {
			fmt.Fprintf(os.Stderr, "wall: planted: %s=%s\n", name, v)
			return v
		}
	}
	return ""
}

func seamEnv() []string {
	if v := os.Getenv(seamVar); v != "" {
		return []string{seamVar + "=" + v}
	}
	return nil
}

func seamNames() []string { return []string{seamVar} }

func seamRecord(line string) error {
	p := os.Getenv("AII_HANDOVER_SEAM_LOG")
	if p == "" {
		return nil
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, line); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func plantEntry(parent int, name string) {
	if fd, err := unix.Openat(parent, name+"/\n", unix.O_CREAT|unix.O_WRONLY|unix.O_EXCL, 0o600); err == nil {
		unix.Close(fd)
	}
}

func plantInHome(home int) {
	if fd, err := unix.Openat(home, "left-by-chown", unix.O_CREAT|unix.O_WRONLY|unix.O_EXCL, 0o600); err == nil {
		unix.Write(fd, []byte("planted\n"))
		unix.Close(fd)
	}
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
			unix.Close(fd)
		}
	}
}
