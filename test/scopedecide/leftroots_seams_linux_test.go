//go:build linux && scopedecideseams

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	bootThen  = "00000000-0000-4000-8000-000000000001"
	bootNow   = "00000000-0000-4000-8000-000000000002"
	machineA  = "0123456789abcdef0123456789abcdef"
	machineB  = "fedcba9876543210fedcba9876543210"
	ext4Magic = "0xef53"
	procMagic = "0x9fa0"
)

const plainMounts = "1 0 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n" +
	"22 1 0:26 / /proc rw,nosuid,nodev,noexec,relatime shared:13 - proc proc rw\n" +
	"23 1 0:27 / /sys rw,nosuid,nodev,noexec,relatime shared:2 - sysfs sysfs rw\n"

type view struct{ boot, procMagic, mounts, machine, fsType, fsDev string }

var thisView = view{boot: bootNow, procMagic: procMagic, mounts: plainMounts, machine: machineA, fsType: ext4Magic, fsDev: "42"}

func (v view) with(f func(*view)) view { f(&v); return v }

func seen(t *testing.T, v view) {
	t.Helper()
	mi := filepath.Join(t.TempDir(), "mountinfo")
	writeFile(t, mi, v.mounts)
	t.Setenv("AII_SCOPEDECIDE_SEAM", fmt.Sprintf("boot-id=%s,proc-magic=%s,mountinfo=%s,machine-id=%s,fs-type=%s,fs-dev=%s",
		v.boot, v.procMagic, mi, v.machine, v.fsType, v.fsDev))
}

var (
	overBootID = thisView.with(func(v *view) {
		v.mounts += "41 22 0:47 /boot_id /proc/sys/kernel/random/boot_id ro,relatime - tmpfs tmpfs rw\n"
	})
	boundSys = thisView.with(func(v *view) {
		v.mounts += "30 22 0:26 /sys /proc/sys ro,nosuid,nodev,noexec,relatime - proc proc rw\n"
	})
	notProcfs = thisView.with(func(v *view) {
		v.procMagic = "0x65735546"
		v.mounts = strings.Replace(plainMounts, "- proc proc rw", "- fuse.lxcfs lxcfs rw", 1)
	})
	noProcMount = thisView.with(func(v *view) {
		v.mounts = strings.Replace(plainMounts, " /proc ", " /elsewhere ", 1)
	})
)

func rootIn(t *testing.T, tmpdir string, v view) string {
	t.Helper()
	seen(t, v)
	return leftRoot(t, tmpdir)
}

func clearLeftIn(t *testing.T, tmpdir, self string, v view) (string, string) {
	t.Helper()
	seen(t, v)
	rc, out, msg := call(calls["clear-left"], tmpdir, self, runID(t, self))
	if rc != 0 {
		t.Fatalf("clear-left: %d %q %q, want 0", rc, out, msg)
	}
	return out, msg
}

func keptAs(t *testing.T, msg, root, why string) {
	t.Helper()
	for _, line := range strings.Split(msg, "\n") {
		if rest, ok := strings.CutPrefix(line, "test scope: kept the genesis folder of "+root+": "); ok {
			if !strings.Contains(rest, why) {
				t.Errorf("clear-left kept %s saying %q, want it to say %q", root, rest, why)
			}
			return
		}
	}
	t.Errorf("clear-left did not name %s as kept (saying %q); its standard error was %q", root, why, msg)
}

func removed(t *testing.T, out string, n int) {
	t.Helper()
	if want := fmt.Sprintf("test scope: genesis folders removed from earlier runs that ended: %d\n", n); !strings.Contains(out, want) {
		t.Errorf("clear-left said %q, want %q", out, want)
	}
}

func TestARunThatStartsClearsOnlyTheGenesisFoldersOfRunsShownToHaveEnded(t *testing.T) {
	seen(t, thisView)
	leftRootsAvailable(t)
	tmpdir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	then := thisView.with(func(v *view) { v.boot = bootThen })

	a3 := rootIn(t, tmpdir, then)
	shellA := sleeper(t)
	a := rootIn(t, tmpdir, thisView)
	end(t, shellA)
	shellB := sleeper(t)
	b := rootIn(t, tmpdir, thisView)
	sleeper(t)
	end(t, shellB)
	b2 := rootIn(t, tmpdir, thisView)
	readB2 := cacheUser(t, b2)
	sleeper(t)
	c := rootIn(t, tmpdir, thisView)
	host := rootIn(t, tmpdir, then.with(func(v *view) { v.machine = machineB }))
	readHost := cacheUser(t, host)

	d1 := rootIn(t, tmpdir, thisView)
	writeFile(t, filepath.Join(d1, markerName), "")
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := rootIn(t, elsewhere, then)
	d2 := rootIn(t, tmpdir, thisView)
	record, err := os.ReadFile(filepath.Join(r, markerName))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(d2, markerName), string(record))
	var d3 []string
	for _, bad := range []view{overBootID, boundSys, notProcfs, noProcMount} {
		d3 = append(d3, rootIn(t, tmpdir, bad.with(func(v *view) { v.boot = bootThen })))
	}
	d4 := rootIn(t, tmpdir, thisView)
	if err := os.Remove(filepath.Join(d4, markerName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r, markerName), filepath.Join(d4, markerName)); err != nil {
		t.Fatal(err)
	}

	other := ""
	if os.Geteuid() == 0 {
		other = filepath.Join(tmpdir, "tmp.OtherAcct1")
		for _, d := range []string{other, filepath.Join(other, "tmp"), filepath.Join(other, "genesis")} {
			if err := os.Mkdir(d, 0o711); err != nil {
				t.Fatal(err)
			}
		}
		writeFile(t, filepath.Join(other, markerName), "")
		writeFile(t, filepath.Join(other, "genesis", "genesis-live-v1.json"), genesisSentinel)
		for _, p := range []string{other, filepath.Join(other, "tmp"), filepath.Join(other, "genesis"), filepath.Join(other, markerName), filepath.Join(other, "genesis", "genesis-live-v1.json")} {
			if err := os.Lchown(p, 65534, 65534); err != nil {
				t.Fatal(err)
			}
		}
	} else {
		t.Log("not root: no folder of another account can be made here, so that case is not asked")
	}
	self := rootIn(t, tmpdir, thisView)
	if err := os.RemoveAll(filepath.Join(self, "genesis")); err != nil {
		t.Fatal(err)
	}

	before, beforeElsewhere := tree(t, tmpdir), tree(t, elsewhere)
	out, msg := clearLeftIn(t, tmpdir, self, thisView)
	removed(t, out, 1)
	for _, root := range []string{a, b, b2, c} {
		keptAs(t, msg, root, "no proof its run has ended")
	}
	keptAs(t, msg, host, "made on another host")
	keptAs(t, msg, d1, "has no record of its run")
	keptAs(t, msg, d2, "is not this folder's")
	for _, root := range d3 {
		keptAs(t, msg, root, "names no boot")
	}
	keptAs(t, msg, d4, "its record is not a regular file")
	notNamed(t, out, msg, a3, self, other, r)
	unchangedBut(t, tmpdir, before, tree(t, tmpdir), a3)

	unchangedBut(t, elsewhere, beforeElsewhere, tree(t, elsewhere))
	for name, read := range map[string]func() (string, error){"b2's": readB2, "the other host's": readHost} {
		if got, err := read(); err != nil || got != genesisSentinel {
			t.Errorf("%s cache user read %q (%v) by the cache's path after clear-left, want %q", name, got, err, genesisSentinel)
		}
	}
}

func TestARunReadFromAnotherViewClearsNothing(t *testing.T) {
	seen(t, thisView)
	leftRootsAvailable(t)
	then := thisView.with(func(v *view) { v.boot = bootThen })
	for _, c := range []struct {
		name   string
		reader view
		why    string
	}{
		{"a file mounted over its boot_id", overBootID, "is not this machine's view"},
		{"procfs's sys bound onto itself", boundSys, "is not this machine's view"},
		{"a /proc that is not a procfs", notProcfs, "the boot id could not be read"},
		{"no /proc in its mount table", noProcMount, "the boot id could not be read"},
		{"an empty boot id", thisView.with(func(v *view) { v.boot = "" }), "the boot id could not be read"},
		{"an NFS filesystem", thisView.with(func(v *view) { v.fsType = "0x6969" }), "is not on a local filesystem"},
		{"a FUSE filesystem", thisView.with(func(v *view) { v.fsType = "0x65735546" }), "is not on a local filesystem"},
		{"another device", thisView.with(func(v *view) { v.fsDev = "43" }), "is not on the filesystem it was made on"},
		{"another machine", thisView.with(func(v *view) { v.machine = machineB }), "made on another host"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tmpdir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ended := rootIn(t, tmpdir, then)
			self := rootIn(t, tmpdir, thisView)
			os.RemoveAll(filepath.Join(self, "genesis"))
			before := tree(t, tmpdir)
			out, msg := clearLeftIn(t, tmpdir, self, c.reader)
			removed(t, out, 0)
			keptAs(t, msg, ended, c.why)
			unchangedBut(t, tmpdir, before, tree(t, tmpdir))
		})
	}
}
