//go:build linux

package main

import (
	"fmt"
	"strings"
	"testing"
)

const (
	tRoot     = "1 0 8:1 / / rw - ext4 /dev/sda1 rw\n"
	tProc     = "22 1 0:26 / /proc rw - proc proc rw\n"
	tSys      = "23 1 0:27 / /sys rw - sysfs sysfs rw\n"
	tBinfmt   = "24 22 0:40 / /proc/sys/fs/binfmt_misc rw - binfmt_misc binfmt_misc rw\n"
	tBootFile = "41 22 0:47 /boot_id /proc/sys/kernel/random/boot_id ro - tmpfs tmpfs rw\n"
	tBoundSys = "30 22 0:26 /sys /proc/sys ro - proc proc rw\n"
)

var mountCases = []struct {
	name      string
	lines     []string
	holder    string
	fstype    string
	why       string
	qualifies bool
}{
	{"one procfs at /proc", []string{tRoot, tProc, tSys}, "/proc", "proc", "", true},
	{"a mount below /proc off the path", []string{tRoot, tProc, tSys, tBinfmt}, "/proc", "proc", "", true},
	{"a file over the boot id", []string{tRoot, tProc, tBootFile}, "/proc/sys/kernel/random/boot_id", "tmpfs", "", false},
	{"procfs's sys bound onto itself", []string{tRoot, tProc, tBoundSys}, "/proc/sys", "proc", "", false},
	{"no mount at /proc", []string{tRoot, tSys}, "/", "ext4", "", false},
	{"a tmpfs stacked over /proc", []string{tRoot, tProc, "50 22 0:60 / /proc rw - tmpfs tmpfs rw\n"}, "/proc", "tmpfs", "", false},

	{"a branch the root's tree does not reach", []string{tRoot, tProc,
		"90 89 0:90 / /proc rw - tmpfs tmpfs rw\n", "91 90 0:91 /sys /proc/sys ro - proc proc rw\n"}, "/proc", "proc", "", false},

	{"a second mount at / beside /proc", []string{tRoot, tProc,
		"60 1 0:70 / / rw - ext4 /dev/sdb1 rw\n", "61 60 0:71 / /proc rw - proc proc rw\n"}, "", "", "which holds it is not known", false},
	{"two mounts at /proc below one root", []string{tRoot, tProc, "51 1 0:61 / /proc rw - proc proc rw\n"}, "", "", "which holds it is not known", false},
	{"two mounts on the path below /proc", []string{tRoot, tProc, tBoundSys, tBootFile}, "", "", "which holds it is not known", false},
	{"two roots", []string{tRoot, tProc, "70 69 0:80 / / rw - ext4 /dev/sdc1 rw\n"}, "", "", "roots at /", false},
	{"no root", []string{tProc, tSys}, "", "", "roots at /", false},
}

func orders(lines []string) [][]string {
	if len(lines) <= 1 {
		return [][]string{lines}
	}
	var out [][]string
	for i := range lines {
		rest := append(append([]string{}, lines[:i]...), lines[i+1:]...)
		for _, o := range orders(rest) {
			out = append(out, append([]string{lines[i]}, o...))
		}
	}
	return out
}

func tables(lines []string) []string {
	var b strings.Builder
	for n := 0; b.Len() < 70<<10; n++ {
		fmt.Fprintf(&b, "%d 1 0:%d / /srv/m%d rw - tmpfs tmpfs rw\n", 1000+n, 1000+n, n)
	}
	pad := b.String()
	var out []string
	for _, o := range orders(lines) {
		t := strings.Join(o, "")
		out = append(out, t, pad+t+pad)
	}
	return out
}

func TestTheMountThatHoldsTheBootIDIsReadDownTheTreeInAnyOrder(t *testing.T) {
	for _, c := range mountCases {
		t.Run(c.name, func(t *testing.T) {
			for i, table := range tables(c.lines) {
				m, why := bootIDHolder(strings.NewReader(table))
				switch {
				case c.holder == "" && (why == "" || !strings.Contains(why, c.why)):
					t.Errorf("table %d: holder %+v, %q; want a refusal saying %q", i, m, why, c.why)
				case c.holder != "" && (why != "" || m.point != c.holder || m.fstype != c.fstype):
					t.Errorf("table %d: holder %+v, %q; want %s of type %s", i, m, why, c.holder, c.fstype)
				}
			}
		})
	}
}

func TestTheHostControlQualifiesNoTableTheWalkRefuses(t *testing.T) {
	for _, c := range mountCases {
		t.Run(c.name, func(t *testing.T) {
			for i, table := range tables(c.lines) {
				alone, over := procMounts(table)
				qualified := alone && !over
				if qualified != c.qualifies {
					t.Errorf("table %d: the host control says qualified %v, want %v", i, qualified, c.qualifies)
				}
				if m, why := bootIDHolder(strings.NewReader(table)); qualified && (why != "" || m.point != "/proc" || m.fstype != "proc") {
					t.Errorf("table %d: the host control qualifies it, and the walk names %+v, %q", i, m, why)
				}
			}
		})
	}
}
