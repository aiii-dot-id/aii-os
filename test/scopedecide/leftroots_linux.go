//go:build linux || android

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const procSuperMagic = 0x9fa0

func tmpdirFilesystem(parent int) (fsType, fsDev uint64, err error) {
	if v, ok := seamLookup("fs-type"); ok {
		if fsType, err = strconv.ParseUint(v, 0, 64); err != nil {
			return 0, 0, err
		}
	} else {
		var st unix.Statfs_t
		if err := unix.Fstatfs(parent, &st); err != nil {
			return 0, 0, err
		}
		fsType = uint64(uint32(st.Type))
	}
	if v, ok := seamLookup("fs-dev"); ok {
		if fsDev, err = strconv.ParseUint(v, 10, 64); err != nil {
			return 0, 0, err
		}
	} else {
		var st unix.Stat_t
		if err := unix.Fstat(parent, &st); err != nil {
			return 0, 0, err
		}
		fsDev = uint64(st.Dev)
	}
	return fsType, fsDev, nil
}

var bootIDPath = []string{"/", "/proc", "/proc/sys", "/proc/sys/kernel", "/proc/sys/kernel/random", "/proc/sys/kernel/random/boot_id"}

func readBootID() (string, string) {
	const unread = "the boot id could not be read"
	magic := uint64(0)
	if v, ok := seamLookup("proc-magic"); ok {
		m, err := strconv.ParseUint(v, 0, 64)
		if err != nil {
			return "", unread + ": the type of /proc could not be read"
		}
		magic = m
	} else {
		var st unix.Statfs_t
		if err := unix.Statfs("/proc", &st); err != nil {
			return "", unread + ": the type of /proc could not be read"
		}
		magic = uint64(uint32(st.Type))
	}
	if magic != procSuperMagic {
		return "", unread + ": /proc is not a procfs"
	}
	table := "/proc/self/mountinfo"
	if v, ok := seamLookup("mountinfo"); ok {
		table = v
	}
	f, err := os.Open(table)
	if err != nil {
		return "", unread + ": the mount table could not be read"
	}
	holder, problem := bootIDHolder(f)
	f.Close()
	switch {
	case problem != "":
		return "", unread + ": " + problem
	case holder.point == "/":
		return "", unread + ": no procfs is mounted at /proc"
	case holder.point != "/proc":
		return "", "this /proc is not this machine's view: " + holder.point + " is mounted over the boot id's path"
	case holder.fstype != "proc":
		return "", unread + ": what is mounted at /proc is not a procfs"
	}
	var boot string
	if v, ok := seamLookup("boot-id"); ok {
		boot = v
	} else {
		b, err := readSmall("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return "", unread
		}
		boot = string(b)
	}
	boot = strings.TrimSpace(boot)
	if !bootIDShape.MatchString(boot) {
		return "", unread
	}
	return boot, ""
}

type mount struct{ id, parent, point, fstype string }

func bootIDHolder(table io.Reader) (mount, string) {
	depth := map[string]int{}
	for i, p := range bootIDPath {
		depth[p] = i
	}
	var all []mount
	ids := map[string]bool{}
	sc := bufio.NewScanner(table)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	for sc.Scan() {
		pre, post, ok := strings.Cut(sc.Text(), " - ")
		fields, after := strings.Fields(pre), strings.Fields(post)
		if !ok || len(fields) < 5 || len(after) < 1 {
			continue
		}
		ids[fields[0]] = true
		if _, onPath := depth[fields[4]]; onPath {
			all = append(all, mount{fields[0], fields[1], fields[4], after[0]})
		}
	}
	if err := sc.Err(); err != nil {
		return mount{}, fmt.Sprintf("the mount table could not be read whole: %v", err)
	}
	var roots []mount
	for _, m := range all {
		if m.point == "/" && (!ids[m.parent] || m.parent == m.id) {
			roots = append(roots, m)
		}
	}
	if len(roots) != 1 {
		return mount{}, fmt.Sprintf("the mount table has %d roots at /, not one", len(roots))
	}
	held := roots[0]
	for steps := 0; steps <= len(all); steps++ {
		var below []mount
		for _, m := range all {
			if m.parent == held.id && m.id != held.id && depth[m.point] >= depth[held.point] {
				below = append(below, m)
			}
		}
		switch len(below) {
		case 0:
			return held, ""
		case 1:
			held = below[0]
		default:
			return mount{}, fmt.Sprintf("%d mounts below the one at %s are on the boot id's path, so which holds it is not known", len(below), held.point)
		}
	}
	return mount{}, "the mount table's tree does not end"
}
