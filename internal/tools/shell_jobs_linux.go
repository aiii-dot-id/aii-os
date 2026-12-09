//go:build linux || android

package tools

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

type procDir interface {
	Readdirnames(n int) ([]string, error)
	Close() error
}

func processGroups() map[int]map[int]uint64 {
	dir, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	return readProcessGroups(dir, "/proc")
}

func readProcessGroups(dir procDir, procRoot string) map[int]map[int]uint64 {
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return nil
	}
	groups := make(map[int]map[int]uint64)
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(procRoot, name, "stat"))
		if err != nil {
			continue
		}
		pgid, started, live := procStat(stat)
		if !live {
			continue
		}
		if groups[pgid] == nil {
			groups[pgid] = make(map[int]uint64)
		}
		groups[pgid][pid] = started
	}
	return groups
}

const pfExiting = 0x00000004

func procStat(stat []byte) (pgid int, started uint64, live bool) {
	name := bytes.LastIndexByte(stat, ')')
	if name < 0 {
		return 0, 0, false
	}
	f := bytes.Fields(stat[name+1:])
	if len(f) < 20 || f[0][0] == 'Z' || f[0][0] == 'X' {
		return 0, 0, false
	}
	if flags, err := strconv.ParseUint(string(f[6]), 10, 64); err != nil || flags&pfExiting != 0 {
		return 0, 0, false
	}
	pgid, err := strconv.Atoi(string(f[2]))
	if err != nil {
		return 0, 0, false
	}
	started, err = strconv.ParseUint(string(f[19]), 10, 64)
	return pgid, started, err == nil
}

type statState int

const (
	statLive statState = iota

	statExited

	statMalformed
)

func procStatStrict(stat []byte) (pgid int, started uint64, st statState) {
	name := bytes.LastIndexByte(stat, ')')
	if name < 0 {
		return 0, 0, statMalformed
	}
	f := bytes.Fields(stat[name+1:])
	if len(f) < 20 || len(f[0]) == 0 {
		return 0, 0, statMalformed
	}
	flags, err := strconv.ParseUint(string(f[6]), 10, 64)
	if err != nil {
		return 0, 0, statMalformed
	}
	if pgid, err = strconv.Atoi(string(f[2])); err != nil {
		return 0, 0, statMalformed
	}
	if started, err = strconv.ParseUint(string(f[19]), 10, 64); err != nil {
		return 0, 0, statMalformed
	}
	if f[0][0] == 'Z' || f[0][0] == 'X' || flags&pfExiting != 0 {
		return pgid, started, statExited
	}
	return pgid, started, statLive
}

func readGroupsStrict(ns []int) map[int]groupRead {
	out := make(map[int]groupRead, len(ns))
	for _, n := range ns {
		out[n] = groupRead{known: true, live: map[int]uint64{}}
	}
	whole := readProcStrict(out)
	if !whole {
		for n, r := range out {
			r.known = false
			out[n] = r
		}
	}
	return out
}

func readProcStrict(out map[int]groupRead) bool {
	dir, err := os.Open("/proc")
	if err != nil {
		return false
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return false
	}
	whole := true
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", name, "stat"))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			whole = false
			continue
		}
		pgid, started, st := procStatStrict(stat)
		if st == statMalformed {
			whole = false
			continue
		}
		if r, ok := out[pid]; ok {
			r.keeperSeen, r.keeperLive = true, st == statLive
			out[pid] = r
			continue
		}
		if r, ok := out[pgid]; ok && st == statLive {
			r.live[pid] = started
		}
	}
	return whole
}
