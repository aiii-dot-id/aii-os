//go:build linux && !android

package tools

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestOnLinuxAnotherObjectAtAStoresPlaceIsNotTakenAsHidden(t *testing.T) {
	base := t.TempDir()
	hostDir, rootDir := filepath.Join(base, "host"), filepath.Join(base, "root")
	in := func(p string) string { return filepath.Join(rootDir, p) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	file := func(path string) {
		t.Helper()
		decoy(t, path, generated(t, filepath.Base(path)))
	}
	must(os.MkdirAll(rootDir, 0o700))
	root, err := os.Open(rootDir)
	must(err)
	defer root.Close()
	h := &holder{ns: []*os.File{nil, nil, nil, root}}

	another := func(name string, h *holder, store string) {
		t.Helper()
		err := h.hides([]string{store})
		var shown *storeShown
		var unasked *storeUnasked
		t.Logf("ROW %s | hides answers: %T | %v", name, err, err)
		switch {
		case err == nil:
			t.Errorf("N22 r3 (0) %s: another object at the store's place was taken as the store hidden", name)
		case errors.As(err, &shown), errors.As(err, &unasked):
			t.Errorf("N22 r3 (0) %s: another object at the store's place must be its own answer, neither shown nor could-not-be-asked: %T %v", name, err, err)
		}
	}

	absent := filepath.Join(hostDir, "absent-in-the-sandbox")
	file(absent)
	if err := h.hides([]string{absent}); err != nil {
		t.Errorf("CONTROL: a store absent in the sandbox must be hidden: %v", err)
	}
	same := filepath.Join(hostDir, "the-same-file")
	file(same)
	must(os.MkdirAll(filepath.Dir(in(same)), 0o700))
	must(os.Link(same, in(same)))
	var shown *storeShown
	if err := h.hides([]string{same}); !errors.As(err, &shown) {
		t.Errorf("CONTROL: the host's own file in the sandbox must be shown: %v", err)
	}

	fileA := filepath.Join(hostDir, "file-and-another-file")
	file(fileA)
	file(in(fileA))
	another("a host file, another file in the sandbox", h, fileA)

	folderB := filepath.Join(hostDir, "folder-and-another-folder")
	file(filepath.Join(folderB, "x"))
	must(os.MkdirAll(in(folderB), 0o700))
	another("a host folder, another folder in the sandbox", h, folderB)

	fileC := filepath.Join(hostDir, "file-and-a-folder")
	file(fileC)
	must(os.MkdirAll(in(fileC), 0o700))
	another("a host file, a folder in the sandbox", h, fileC)

	folderD := filepath.Join(hostDir, "folder-and-a-file")
	file(filepath.Join(folderD, "x"))
	file(in(folderD))
	another("a host folder, a file in the sandbox", h, folderD)

	fileE := filepath.Join(hostDir, "file-and-a-link-to-it")
	file(fileE)
	must(os.Symlink(fileE, in(fileE)))
	another("a host file, in the sandbox a link that leads to it", h, fileE)

	folderF := filepath.Join(hostDir, "folder-and-a-link-to-it")
	file(filepath.Join(folderF, "x"))
	must(os.Symlink(folderF, in(folderF)))
	another("a host folder, in the sandbox a link that leads to it", h, folderF)

	const row = "a host folder, in the sandbox a plain folder on a tmpfs"
	shm, err := os.MkdirTemp("/dev/shm", "n22-r3-")
	if err != nil {
		t.Logf("ROW %s | NOT MADE: %v", row, err)
		return
	}
	t.Cleanup(func() { os.RemoveAll(shm) })
	var fs syscall.Statfs_t
	if err := syscall.Statfs(shm, &fs); err != nil || int64(fs.Type) != 0x01021994 {
		t.Logf("ROW %s | NOT MADE: /dev/shm is not a tmpfs here (type %#x, %v)", row, int64(fs.Type), err)
		return
	}
	folderG := filepath.Join(hostDir, "folder-and-a-tmpfs-folder")
	file(filepath.Join(folderG, "x"))
	must(os.MkdirAll(filepath.Join(shm, folderG), 0o700))
	shmRoot, err := os.Open(shm)
	must(err)
	defer shmRoot.Close()
	another(row, &holder{ns: []*os.File{nil, nil, nil, shmRoot}}, folderG)
}
