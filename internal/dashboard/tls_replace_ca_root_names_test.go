package dashboard

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

type rootNameEntry struct {
	link  string
	isDir bool
	data  []byte
}

func readRootNameEntry(t *testing.T, path string) rootNameEntry {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("look at %s: %v", path, err)
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			t.Fatal(err)
		}
		return rootNameEntry{link: target}
	case info.IsDir():
		return rootNameEntry{isDir: true}
	default:
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return rootNameEntry{data: data}
	}
}

const errPrivilegeNotHeld = syscall.Errno(1314)

func linkOrSkip(t *testing.T, target, name string) {
	t.Helper()
	err := os.Symlink(target, name)
	switch {
	case err == nil:
	case runtime.GOOS == "windows" && errors.Is(err, errPrivilegeNotHeld):
		t.Skipf("a symbolic link cannot be made here without the symbolic-link privilege: %v", err)
	default:
		t.Fatalf("make the symbolic link %s: %v", filepath.Base(name), err)
	}
}

func changedAspect(b, a rootNameEntry) string {
	switch {
	case (b.link == "") != (a.link == "") || b.isDir != a.isDir:
		return "type"
	case b.link != a.link:
		return "link target"
	case !bytes.Equal(b.data, a.data):
		return "contents"
	}
	return ""
}

func TestAReplaceRefusesARootNameThatIsNotAPlainFile(t *testing.T) {
	cases := []struct {
		name string

		arrange func(t *testing.T, dir string) []string
	}{
		{"dangling_key_link", func(t *testing.T, dir string) []string {
			key := filepath.Join(dir, "dashboard-ca.key")
			if err := os.Remove(key); err != nil {
				t.Fatal(err)
			}
			linkOrSkip(t, "dashboard-ca.key.elsewhere", key)
			return []string{key}
		}},
		{"live_key_link", func(t *testing.T, dir string) []string {
			key := filepath.Join(dir, "dashboard-ca.key")
			moved := filepath.Join(dir, "dashboard-ca.key.real")
			if err := os.Rename(key, moved); err != nil {
				t.Fatal(err)
			}
			linkOrSkip(t, "dashboard-ca.key.real", key)
			return []string{key, moved}
		}},
		{"cert_link", func(t *testing.T, dir string) []string {
			cert := filepath.Join(dir, "dashboard-ca.crt")
			moved := filepath.Join(dir, "dashboard-ca.crt.real")
			if err := os.Rename(cert, moved); err != nil {
				t.Fatal(err)
			}
			linkOrSkip(t, "dashboard-ca.crt.real", cert)
			return []string{cert, moved}
		}},
		{"key_is_a_directory", func(t *testing.T, dir string) []string {
			key := filepath.Join(dir, "dashboard-ca.key")
			if err := os.Remove(key); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(key, 0o700); err != nil {
				t.Fatal(err)
			}
			return []string{key}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			seedLegacy022RootAndLoopbackLeaf(t, dir)
			names := c.arrange(t, dir)
			cert := filepath.Join(dir, "dashboard-ca.crt")
			names = append(names, cert)
			before := map[string]rootNameEntry{}
			for _, n := range names {
				before[n] = readRootNameEntry(t, n)
			}

			standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", certRefused))
			_, err := ReplaceCA(dir)
			if err == nil || !strings.Contains(err.Error(), "is not a regular file") || !strings.Contains(err.Error(), "nothing was replaced") {
				t.Fatalf("A ROOT NAME THAT IS NOT A PLAIN FILE WAS NOT REFUSED: %v", err)
			}
			for _, n := range names {
				if what := changedAspect(before[n], readRootNameEntry(t, n)); what != "" {
					t.Fatalf("the refused replace changed the %s of %s", what, filepath.Base(n))
				}
			}
			if archived, _ := filepath.Glob(cert + ".replaced-*"); len(archived) != 0 {
				t.Fatalf("the refused replace archived the certificate: %q", archived)
			}
		})
	}
}

func TestAFailedReplaceKeepsNoSecondCopyOfTheRootKey(t *testing.T) {
	dir := t.TempDir()
	seedLegacy022RootAndLoopbackLeaf(t, dir)
	key := filepath.Join(dir, "dashboard-ca.key")
	other := filepath.Join(dir, "a-second-name-of-the-root-key")
	if err := os.Link(key, other); err != nil {
		t.Fatalf("give the root key a second name: %v", err)
	}
	before := readRootPair(t, dir)
	standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", certRefused))
	_, err := ReplaceCA(dir)
	assertFailedReplaceLeftTheRootItFound(t, dir, before, true, err)
	left, rerr := os.ReadFile(other)
	if rerr != nil {
		t.Fatalf("read the second name: %v", rerr)
	}
	if len(left) != 0 {
		t.Fatalf("the second name of the root key holds %d bytes after the failed replace; it must be left empty", len(left))
	}
}
