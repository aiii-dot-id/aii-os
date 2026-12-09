//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
	"golang.org/x/sys/unix"
)

const recordHead = "aii run record 1"

type hostView struct {
	machine       string
	fsType, fsDev uint64
	fsErr         error
	boot          string
	bootProblem   string
}

func readHostView(parent int) hostView {
	v := hostView{machine: readMachineID()}
	v.fsType, v.fsDev, v.fsErr = tmpdirFilesystem(parent)
	v.boot, v.bootProblem = readBootID()
	return v
}

var (
	machineIDShape = regexp.MustCompile(`^[0-9a-f]{32}$`)
	bootIDShape    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	folderIDShape  = regexp.MustCompile(`^[0-9]+:[0-9]+$`)
	runNameShape   = regexp.MustCompile(`^tmp\.[A-Za-z0-9]{10}$`)
)

func readMachineID() string {
	raw, ok := seamLookup("machine-id")
	if !ok {
		b, err := readSmall("/etc/machine-id")
		if err != nil {
			return ""
		}
		raw = string(b)
	}
	id := strings.TrimSpace(raw)
	if !machineIDShape.MatchString(id) {
		return ""
	}
	return id
}

func readSmall(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 64<<10 {
		return nil, errors.New("too long")
	}
	return raw, nil
}

func localFilesystem(t uint64) bool {
	switch t {
	case 0xef53, 0x58465342, 0x9123683e, 0x01021994:
		return true
	}
	return false
}

func makeRecord(id string, v hostView) []byte {
	machine, boot := v.machine, v.boot
	if machine == "" {
		machine = "none"
	}
	if boot == "" {
		boot = "none"
	}
	fsType, fsDev := "none", "none"
	if v.fsErr == nil {
		fsType, fsDev = fmt.Sprintf("%#x", v.fsType), strconv.FormatUint(v.fsDev, 10)
	}
	return fmt.Appendf(nil, "%s\nfolder %s\nmachine %s\nfs-type %s\nfs-dev %s\nboot %s\n", recordHead, id, machine, fsType, fsDev, boot)
}

type runRecord struct {
	folder, machine, boot string
	fsType, fsDev         uint64
	fsKnown               bool
}

func parseRecord(raw []byte) (runRecord, bool) {
	var r runRecord
	s := string(raw)
	if !strings.HasSuffix(s, "\n") {
		return r, false
	}
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	keys := []string{"folder", "machine", "fs-type", "fs-dev", "boot"}
	if len(lines) != 1+len(keys) || lines[0] != recordHead {
		return r, false
	}
	vals := map[string]string{}
	for i, k := range keys {
		v, ok := strings.CutPrefix(lines[i+1], k+" ")
		if !ok || v == "" || strings.ContainsAny(v, " \t") {
			return r, false
		}
		vals[k] = v
	}
	if !folderIDShape.MatchString(vals["folder"]) {
		return r, false
	}
	r.folder = vals["folder"]
	switch m := vals["machine"]; {
	case m == "none":
	case machineIDShape.MatchString(m):
		r.machine = m
	default:
		return r, false
	}
	switch b := vals["boot"]; {
	case b == "none":
	case bootIDShape.MatchString(b):
		r.boot = b
	default:
		return r, false
	}
	switch t, d := vals["fs-type"], vals["fs-dev"]; {
	case t == "none" && d == "none":
	default:
		ft, err1 := strconv.ParseUint(t, 0, 64)
		fd, err2 := strconv.ParseUint(d, 10, 64)
		if err1 != nil || err2 != nil || !strings.HasPrefix(t, "0x") {
			return r, false
		}
		r.fsType, r.fsDev, r.fsKnown = ft, fd, true
	}
	return r, true
}

func writeRecord(parent, fd int, id string) error {
	rec := makeRecord(id, readHostView(parent))
	m, err := unix.Openat(fd, markerName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	n, werr := unix.Write(m, rec)
	cerr := unix.Close(m)
	switch {
	case werr != nil:
		return werr
	case n != len(rec):
		return fmt.Errorf("%d of its %d bytes were written", n, len(rec))
	}
	return cerr
}

func clearLeft(args []string, stdout, stderr io.Writer) int {
	if len(args) != 3 || args[0] == "" || args[1] == "" || !folderIDShape.MatchString(args[2]) {
		usage(stderr)
		return 2
	}
	tmpdir, self, selfID := filepath.Clean(args[0]), filepath.Clean(args[1]), args[2]
	if filepath.Dir(self) != tmpdir {
		say(stderr, "%s is not a run folder of %s; no genesis folder is cleared", self, tmpdir)
		return 2
	}
	parent, err := unix.Open(tmpdir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		say(stderr, "TMPDIR %s cannot be opened: %v; no genesis folder is cleared", tmpdir, err)
		return 1
	}
	defer unix.Close(parent)
	if err := parentHolds(parent); err != nil {
		say(stderr, "no genesis folder is cleared in %s: %v", tmpdir, err)
		return 1
	}

	me := uint32(os.Geteuid())
	if st, err := fstatat(parent, filepath.Base(self)); err != nil || st.mode&unix.S_IFMT != unix.S_IFDIR || st.uid != me || st.id != selfID {
		found := fmt.Sprintf("%s, owner %d, mode %o", st.id, st.uid, st.mode)
		if err != nil {
			found = err.Error()
		}
		say(stderr, "%s is not this run's folder in the TMPDIR opened (made %s, found %s); no genesis folder is cleared", self, selfID, found)
		return 1
	}
	list, err := names(parent)
	if err != nil {
		say(stderr, "TMPDIR %s cannot be listed: %v; no genesis folder is cleared", tmpdir, err)
		return 1
	}
	v := readHostView(parent)
	rc, removed := 0, 0
	for _, name := range list {
		if name == filepath.Base(self) || !runNameShape.MatchString(name) {
			continue
		}

		st, err := fstatat(parent, name)
		if err != nil || st.mode&unix.S_IFMT != unix.S_IFDIR || st.uid != me {
			continue
		}
		path := filepath.Join(tmpdir, name)
		fd, err := openDir(parent, name)
		if err != nil {
			say(stderr, "run folder %s could not be opened: %v; whether it holds a genesis folder is not known", path, err)
			continue
		}
		switch judged, err := clearOne(parent, fd, name, path, st.id, v, stderr); {
		case err != nil:
			say(stderr, genesisKept, path, err, filepath.Join(path, genesisName))
			rc = 1
		case judged:
			removed++
		}
		unix.Close(fd)
	}
	if w := answer(stdout, "genesis folders removed", fmt.Sprintf("test scope: genesis folders removed from earlier runs that ended: %d\n", removed), stderr); w != 0 {
		return w
	}
	return rc
}

func clearOne(parent, fd int, name, path, id string, v hostView, stderr io.Writer) (bool, error) {
	st, err := fstat(fd)
	if err != nil || st.id != id {

		return false, nil
	}
	if _, err := fstatat(fd, genesisName); errors.Is(err, unix.ENOENT) {
		return false, nil
	} else if err != nil {
		say(stderr, "kept the genesis folder of %s: whether it is there could not be read: %v", path, err)
		return false, nil
	}
	why := endedWhy(fd, id, v)
	if why == "" && st.mode&0o022 != 0 {

		why = fmt.Sprintf("its folder can be written by another account (mode %o), so its record is no proof", st.mode&0o7777)
	}
	if why != "" {
		say(stderr, "kept the genesis folder of %s: %s", path, why)
		return false, nil
	}
	r := &runDir{parent: parent, fd: fd, path: path, name: name, id: id}
	if err := r.dropGenesis(); err != nil {
		return false, err
	}
	return true, nil
}

func endedWhy(fd int, id string, v hostView) string {
	var st unix.Stat_t
	err := unix.Fstatat(fd, markerName, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case errors.Is(err, unix.ENOENT):
		return "it has no record of its run"
	case err != nil:
		return fmt.Sprintf("its record could not be read: %v", err)
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return "its record is not a regular file"
	case st.Uid != uint32(os.Geteuid()):
		return fmt.Sprintf("its record is not the runner's own (owner %d), so it is no proof", st.Uid)
	case st.Mode&0o022 != 0:
		return fmt.Sprintf("its record can be written by another account (mode %o), so it is no proof", st.Mode&0o7777)
	case st.Size == 0:
		return "it has no record of its run"
	}

	f, err := opener.Read(fmt.Sprintf("/dev/fd/%d/%s", fd, markerName), opener.Record(opener.RunRecord))
	if err != nil {
		return fmt.Sprintf("it has no record of its run that this runner made: %v", err)
	}
	var after unix.Stat_t
	if err := unix.Fstatat(fd, markerName, &after, unix.AT_SYMLINK_NOFOLLOW); err != nil || after.Dev != st.Dev || after.Ino != st.Ino {
		return "its record changed while it was read"
	}
	rec, ok := parseRecord(f.Bytes())
	switch {
	case !ok:
		return "it has no record of its run that this runner made"
	case rec.folder != id:
		return "its record is not this folder's"
	case rec.machine == "":
		return "its record names no machine"
	case v.machine == "":
		return "this host's machine id could not be read"
	case rec.machine != v.machine:
		return "it was made on another host"
	case v.fsErr != nil:
		return fmt.Sprintf("the filesystem of its TMPDIR could not be read: %v", v.fsErr)
	case !rec.fsKnown || !localFilesystem(rec.fsType) || !localFilesystem(v.fsType):
		return "it is not on a local filesystem"
	case rec.fsType != v.fsType:
		return "its filesystem is not of the type it was made on"
	case rec.fsDev != v.fsDev:
		return "it is not on the filesystem it was made on"
	case rec.boot == "":
		return "its record names no boot"
	case v.boot == "":
		return v.bootProblem
	case rec.boot == v.boot:
		return "there is no proof its run has ended: it was made in this boot"
	}
	return ""
}
