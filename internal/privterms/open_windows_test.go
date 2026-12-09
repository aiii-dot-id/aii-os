//go:build windows

package privterms

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsJunctionRefusedAsAncestorAndLeaf(t *testing.T) {
	terms, err := Parse("word:Zorvath\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatalf("MkdirAll root: %v", err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatalf("MkdirAll outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "open.txt"), []byte("safe in-root content\n"), 0o600); err != nil {
		t.Fatalf("WriteFile open.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("Zorvath outside root\n"), 0o600); err != nil {
		t.Fatalf("WriteFile secret.txt: %v", err)
	}
	jPath := filepath.Join(root, "j")
	cmdExe := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	if out, err := exec.Command(cmdExe, "/c", "mklink", "/J", jPath, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %s -> %s failed: %v: %s", jPath, outside, err, out)
	}

	rootFS, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer rootFS.Close()

	f, isSym, err := openWorktreeRegular(rootFS, "open.txt", "open.txt")
	if err != nil || isSym || f == nil {
		t.Fatalf("openWorktreeRegular(open.txt) = (%v, %v, %v); want regular file", f, isSym, err)
	}
	raw, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(raw) != "safe in-root content\n" {
		t.Fatalf("read open.txt = (%q, %v)", string(raw), err)
	}
	var okRep Report
	if err := scanWorktreeEntry(rootFS, RepoID(ProfileHost, SidePrivate), "open.txt", ProfilePublic, terms, &okRep); err != nil {
		t.Fatalf("scanWorktreeEntry(open.txt): %v", err)
	}
	if okRep.BlobsChecked != 1 || len(okRep.Findings) != 0 {
		t.Fatalf("unexpected control report: %+v", okRep)
	}

	var ancRep Report
	ancErr := scanWorktreeEntry(rootFS, RepoID(ProfileHost, SidePrivate), "j/secret.txt", ProfilePublic, terms, &ancRep)
	if ancErr == nil {
		t.Fatalf("scanWorktreeEntry(j/secret.txt) succeeded across Windows junction, want refusal (rep=%+v)", ancRep)
	}
	if !strings.Contains(ancErr.Error(), "refused: non-directory ancestor j in path j/secret.txt") &&
		!strings.Contains(ancErr.Error(), "refused: symlink ancestor j in path j/secret.txt") {
		t.Fatalf("scanWorktreeEntry(j/secret.txt) err = %q; want scanner ancestor refusal category", ancErr.Error())
	}
	if ancRep.BlobsChecked != 0 || len(ancRep.Findings) != 0 {
		t.Fatalf("junction ancestor leaked into scan report: %+v", ancRep)
	}

	jf, jsym, jerr := openWorktreeRegular(rootFS, "j", "j")
	if jf != nil {
		_ = jf.Close()
	}
	if jerr == nil || jf != nil || jsym || !strings.Contains(jerr.Error(), "refused: non-regular file j (mode ") {
		t.Fatalf("openWorktreeRegular(j) = (%v, %v, %v); want scanner non-regular refusal category", jf, jsym, jerr)
	}
	var leafRep Report
	leafErr := scanWorktreeEntry(rootFS, RepoID(ProfileHost, SidePrivate), "j", ProfilePublic, terms, &leafRep)
	if leafErr == nil || !strings.Contains(leafErr.Error(), "refused: non-regular file j (mode ") {
		t.Fatalf("scanWorktreeEntry(j) err = %v; want scanner non-regular refusal category", leafErr)
	}

	var bsRep Report
	if err := scanWorktreeEntry(rootFS, RepoID(ProfileHost, SidePrivate), `sub\open.txt`, ProfilePublic, terms, &bsRep); err == nil || !strings.Contains(err.Error(), "unsupported backslash") {
		t.Fatalf("scanWorktreeEntry backslash err = %v; want unsupported backslash refusal", err)
	}
}
