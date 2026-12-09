//go:build darwin && !ios

package tools

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDarwinShellKernelProtectsNewAndReplacedOperatorStore(t *testing.T) {
	root := t.TempDir()
	identity := t.TempDir()
	store := filepath.Join(root, ".aws")
	file := filepath.Join(store, "marker")
	sibling := filepath.Join(root, "allowed")
	if err := os.WriteFile(sibling, []byte("ordinary sibling\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := shellWall{boundary: true, roots: []string{root}}
	argv := []string{"-c", `printf 'ready\n'; while read -r step; do /bin/cat "$1" 2>&1; printf 'rc=%s\n' "$?"; /bin/cat "$2"; done`, "fixture", file, sibling}
	bin, args, err := behindWallWithStores(identity, w, "/bin/sh", argv, []string{store}, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, bin, args...)
	child.Env = []string{"LC_ALL=C", "HOME=" + identity, "PATH=/usr/bin:/bin"}
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if err := child.Wait(); err != nil {
			t.Errorf("continuing child: %v", err)
		}
	}()
	read := bufio.NewScanner(out)
	if !read.Scan() || read.Text() != "ready" {
		t.Fatal("continuing child failed before the first barrier")
	}
	if err := os.Mkdir(store, 0700); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"first", "second", "third"} {
		if marker == "third" {
			if err := os.Rename(store, filepath.Join(root, "old-store")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(store, 0700); err != nil {
				t.Fatal(err)
			}
		}
		replacement := filepath.Join(store, "replacement")
		if err := os.WriteFile(replacement, []byte(marker+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, file); err != nil {
			t.Fatal(err)
		}
		want := marker + "\n"
		if b, err := exec.CommandContext(ctx, "/bin/cat", file).Output(); err != nil || string(b) != want {
			t.Fatalf("unwalled control: %q %v", b, err)
		}
		if _, err := fmt.Fprintln(in, "read"); err != nil {
			t.Fatal(err)
		}
		if !read.Scan() || !deniedStoreRead(read.Text()) || !read.Scan() || read.Text() != "rc=1" {
			t.Fatalf("continuing child denial for %s: %q", marker, read.Text())
		}
		if !read.Scan() || read.Text() != "ordinary sibling" {
			t.Fatalf("parent grant lost ordinary sibling: %q", read.Text())
		}
		freshBin, freshArgs, err := behindWallWithStores(identity, w, "/bin/cat", []string{file}, []string{store}, []string{root})
		if err != nil {
			t.Fatal(err)
		}
		fresh := exec.CommandContext(ctx, freshBin, freshArgs...)
		fresh.Env = child.Env
		report, err := fresh.CombinedOutput()
		if err == nil || !deniedStoreRead(string(report)) || strings.Contains(string(report), want) {
			t.Fatalf("fresh child: %q %v", report, err)
		}
	}
}

func TestDarwinShellKernelBlocksWalledBypassAttempts(t *testing.T) {
	const secret = "walled-bypass-secret-value"

	setup := func(t *testing.T) (root, identity, parent, store, file, sibling string) {
		t.Helper()
		root = t.TempDir()
		identity = t.TempDir()
		parent = filepath.Join(root, "Library", "Application Support", "Google")
		store = filepath.Join(parent, "Chrome")
		file = filepath.Join(store, "marker")
		sibling = filepath.Join(root, "allowed")
		if err := os.MkdirAll(store, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(secret+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibling, []byte("ordinary sibling\n"), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if b, err := exec.CommandContext(ctx, "/bin/cat", file).Output(); err != nil || string(b) != secret+"\n" {
			t.Fatalf("unwalled control: %q %v", b, err)
		}
		return root, identity, parent, store, file, sibling
	}

	runWalled := func(t *testing.T, root, identity, store, script string, scriptArgs ...string) (string, error) {
		t.Helper()
		w := shellWall{boundary: true, roots: []string{root}}
		argv := append([]string{"-c", script, "fixture"}, scriptArgs...)
		bin, args, err := behindWallWithStores(identity, w, "/bin/sh", argv, []string{store}, []string{root})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = []string{"LC_ALL=C", "HOME=" + identity, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Run("rename_store_parent", func(t *testing.T) {
		root, identity, parent, store, file, _ := setup(t)
		moveSrc := filepath.Join(root, "move-me")
		moveDst := filepath.Join(root, "moved-ok")
		if err := os.Mkdir(moveSrc, 0700); err != nil {
			t.Fatal(err)
		}
		movedInRoot := filepath.Join(root, "moved-google")
		movedInHome := filepath.Join(identity, "moved-google")
		script := `
/bin/mv "$1" "$2" 2>&1; printf 'ctrl_mv_rc=%s\n' "$?"
/bin/mv "$3" "$4" 2>&1; printf 'root_mv_rc=%s\n' "$?"
/bin/cat "$4/Chrome/marker" 2>&1; printf 'root_cat_rc=%s\n' "$?"
/bin/mv "$3" "$5" 2>&1; printf 'home_mv_rc=%s\n' "$?"
/bin/cat "$5/Chrome/marker" 2>&1; printf 'home_cat_rc=%s\n' "$?"
`
		report, err := runWalled(t, root, identity, store, script, moveSrc, moveDst, parent, movedInRoot, movedInHome)
		if err != nil {
			t.Fatalf("walled shell error: %v\n%s", err, report)
		}
		if !strings.Contains(report, "ctrl_mv_rc=0\n") {
			t.Fatalf("positive sibling rename control failed:\n%s", report)
		}
		if strings.Contains(report, secret) {
			t.Fatalf("renamed parent exposed store bytes:\n%s", report)
		}
		if strings.Contains(report, "root_mv_rc=0\n") || strings.Contains(report, "home_mv_rc=0\n") {
			t.Fatalf("store parent rename succeeded inside wall:\n%s", report)
		}
		if !deniedStoreRead(report) {
			t.Fatalf("expected kernel denial for store parent rename:\n%s", report)
		}
		if _, err := os.Stat(movedInRoot); !os.IsNotExist(err) {
			t.Fatalf("movedInRoot exists after refused rename: %v", err)
		}
		if _, err := os.Stat(movedInHome); !os.IsNotExist(err) {
			t.Fatalf("movedInHome exists after refused rename: %v", err)
		}
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("original store file missing: %v", err)
		}
	})

	t.Run("hardlink_store_file", func(t *testing.T) {
		root, identity, _, store, file, sibling := setup(t)
		ctrlLink := filepath.Join(root, "allowed-hardlink")
		linkInRoot := filepath.Join(root, "hardlinked-marker")
		linkInHome := filepath.Join(identity, "hardlinked-marker")
		script := `
/bin/ln "$1" "$2" 2>&1; printf 'ctrl_ln_rc=%s\n' "$?"
/bin/cat "$2" 2>&1; printf 'ctrl_cat_rc=%s\n' "$?"
/bin/ln "$3" "$4" 2>&1; printf 'root_ln_rc=%s\n' "$?"
/bin/cat "$4" 2>&1; printf 'root_cat_rc=%s\n' "$?"
/bin/ln "$3" "$5" 2>&1; printf 'home_ln_rc=%s\n' "$?"
/bin/cat "$5" 2>&1; printf 'home_cat_rc=%s\n' "$?"
`
		report, err := runWalled(t, root, identity, store, script, sibling, ctrlLink, file, linkInRoot, linkInHome)
		if err != nil {
			t.Fatalf("walled shell error: %v\n%s", err, report)
		}
		if !strings.Contains(report, "ctrl_ln_rc=0\n") || !strings.Contains(report, "ordinary sibling\n") {
			t.Fatalf("positive sibling hardlink control failed:\n%s", report)
		}
		if strings.Contains(report, secret) {
			t.Fatalf("hardlink into granted place exposed store bytes:\n%s", report)
		}
		if strings.Contains(report, "root_cat_rc=0\n") || strings.Contains(report, "home_cat_rc=0\n") {
			t.Fatalf("hardlinked store file was readable inside wall:\n%s", report)
		}
		if !deniedStoreRead(report) {
			t.Fatalf("expected kernel denial for store hardlink:\n%s", report)
		}
	})

	t.Run("symlink_store_file", func(t *testing.T) {
		root, identity, _, store, file, sibling := setup(t)
		ctrlSym := filepath.Join(root, "allowed-symlink")
		symInRoot := filepath.Join(root, "symlinked-marker")
		symInHome := filepath.Join(identity, "symlinked-marker")
		script := `
/bin/ln -s "$1" "$2" 2>&1; printf 'ctrl_ln_rc=%s\n' "$?"
/bin/cat "$2" 2>&1; printf 'ctrl_cat_rc=%s\n' "$?"
/bin/ln -s "$3" "$4" 2>&1; printf 'root_ln_rc=%s\n' "$?"
/bin/cat "$4" 2>&1; printf 'root_cat_rc=%s\n' "$?"
/bin/ln -s "$3" "$5" 2>&1; printf 'home_ln_rc=%s\n' "$?"
/bin/cat "$5" 2>&1; printf 'home_cat_rc=%s\n' "$?"
`
		report, err := runWalled(t, root, identity, store, script, sibling, ctrlSym, file, symInRoot, symInHome)
		if err != nil {
			t.Fatalf("walled shell error: %v\n%s", err, report)
		}
		if !strings.Contains(report, "ctrl_ln_rc=0\n") || !strings.Contains(report, "ordinary sibling\n") {
			t.Fatalf("positive sibling symlink control failed:\n%s", report)
		}
		if strings.Contains(report, secret) {
			t.Fatalf("symlink to store file exposed store bytes:\n%s", report)
		}
		if strings.Contains(report, "root_cat_rc=0\n") || strings.Contains(report, "home_cat_rc=0\n") {
			t.Fatalf("symlinked store file was readable inside wall:\n%s", report)
		}
		if !deniedStoreRead(report) {
			t.Fatalf("expected kernel denial for store symlink read:\n%s", report)
		}
	})
}

func TestDarwinBehindWallWithStoresRejectsNonDirectoryAncestor(t *testing.T) {
	root := t.TempDir()
	identity := t.TempDir()
	w := shellWall{boundary: true, roots: []string{root}}

	futureUnderDir := filepath.Join(root, "absent-parent", "future-store")
	if _, _, err := behindWallWithStores(identity, w, "/bin/sh", []string{"-c", "true"}, []string{futureUnderDir}, []string{root}); err != nil {
		t.Fatalf("absent future store under directory refused: %v", err)
	}

	ordinaryFile := filepath.Join(root, "ordinary-file")
	if err := os.WriteFile(ordinaryFile, []byte("not-a-directory\n"), 0600); err != nil {
		t.Fatal(err)
	}
	underFile := filepath.Join(ordinaryFile, "nested-store")
	if _, _, err := behindWallWithStores(identity, w, "/bin/sh", []string{"-c", "true"}, []string{underFile}, []string{root}); err == nil || !strings.Contains(err.Error(), underFile) {
		t.Fatalf("non-directory ancestor error = %v, want location %q named", err, underFile)
	}

	linkToFile := filepath.Join(root, "link-to-file")
	if err := os.Symlink(ordinaryFile, linkToFile); err != nil {
		t.Fatal(err)
	}
	underLinkToFile := filepath.Join(linkToFile, "nested-store")
	if _, _, err := behindWallWithStores(identity, w, "/bin/sh", []string{"-c", "true"}, []string{underLinkToFile}, []string{root}); err == nil || !strings.Contains(err.Error(), underLinkToFile) {
		t.Fatalf("symlink-to-file ancestor error = %v, want location %q named", err, underLinkToFile)
	}
}

func deniedStoreRead(report string) bool {
	return strings.Contains(report, "Operation not permitted") || strings.Contains(report, "Permission denied")
}
