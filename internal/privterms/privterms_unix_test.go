//go:build !windows

package privterms

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestScanWorktreeRefusesIndexedNonRegularFIFO(t *testing.T) {
	repo := initTestRepo(t)
	writeRepoFile(t, repo, "ok.txt", []byte("clean\n"), 0o644)
	writeRepoFile(t, repo, "tracked.fifo", []byte("placeholder\n"), 0o644)
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "index tracked path")

	fifoPath := filepath.Join(repo, "tracked.fifo")
	if err := os.Remove(fifoPath); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	listed := runGit(t, repo, "ls-files", "--cached", "--others", "--exclude-standard")
	if !strings.Contains(listed, "tracked.fifo") {
		t.Fatalf("expected git ls-files to include tracked.fifo, got:\n%s", listed)
	}

	_, err := ScanWorktreeUnbound(repo, 1, syntheticTerms(t))
	if err == nil {
		t.Fatal("expected refusal on indexed FIFO in worktree, got nil")
	}
	if !strings.Contains(err.Error(), "non-regular file") || !strings.Contains(err.Error(), "tracked.fifo") {
		t.Fatalf("unexpected error for indexed FIFO: %v", err)
	}
}

func TestScanWorktreeSymlinksInRootDanglingAndExternal(t *testing.T) {
	terms := syntheticTerms(t)

	t.Run("in_root_symlink_not_followed_and_counted_as_symlink", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "plain.txt", []byte("clean\n"), 0o644)
		writeRepoFile(t, repo, "docs/secret.txt", []byte("Zorvath inside excluded docs\n"), 0o644)
		if err := os.Symlink("docs/secret.txt", filepath.Join(repo, "inroot-link")); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "in-root symlink to excluded docs")
		m := singleRepoManifest(t, ProfileHost, SidePrivate, repo)

		cRep, err := ScanCommit(repo, "HEAD", ProfileHost, SidePrivate, ProfileHost, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		wRep, err := ScanWorktree(repo, ProfileHost, SidePrivate, ProfileHost, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanWorktree err: %v", err)
		}
		for name, rep := range map[string]*Report{"commit": cRep, "worktree": wRep} {
			if rep.EntriesTotal != 3 || rep.BlobsChecked != 1 || rep.BlobsExcluded != 1 || rep.SymlinksChecked != 1 {
				t.Fatalf("%s counts = %+v, want total=3 blobs=1 excluded=1 symlinks=1", name, rep)
			}
			if len(rep.Findings) != 0 {
				t.Fatalf("%s followed in-root symlink into target file: %q", name, rep.Findings)
			}
		}
	})

	t.Run("dangling_symlink_target_text_scanned_and_refused_in_both_modes", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "plain.txt", []byte("clean\n"), 0o644)
		if err := os.Symlink(filepath.Join(t.TempDir(), "Zorvath", "target"), filepath.Join(repo, "dangling-link")); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "dangling dirty symlink")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		cRep, err := ScanCommit(repo, "HEAD", "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		wRep, err := ScanWorktree(repo, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanWorktree err: %v", err)
		}
		want := []string{"dangling-link:1 contains private term #1 (word)"}
		for name, rep := range map[string]*Report{"commit": cRep, "worktree": wRep} {
			if rep.EntriesTotal != 2 || rep.BlobsChecked != 1 || rep.SymlinksChecked != 1 {
				t.Fatalf("%s dropped or misclassified dangling symlink: %+v", name, rep)
			}
			if !slices.Equal(rep.Findings, want) {
				t.Fatalf("%s findings = %q, want %q", name, rep.Findings, want)
			}
			for _, f := range rep.Findings {
				if strings.Contains(f, "Zorvath") {
					t.Fatalf("%s finding leaked term: %s", name, f)
				}
			}
		}
	})

	t.Run("external_symlink_not_followed_in_worktree", func(t *testing.T) {
		outside := t.TempDir()
		extSecret := filepath.Join(outside, "clean-name.txt")
		if err := os.WriteFile(extSecret, []byte("Zorvath outside\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "plain.txt", []byte("clean\n"), 0o644)
		if err := os.Symlink(extSecret, filepath.Join(repo, "ext-link")); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "external symlink")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		cRep, err := ScanCommit(repo, "HEAD", "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		wRep, err := ScanWorktree(repo, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanWorktree err: %v", err)
		}
		for name, rep := range map[string]*Report{"commit": cRep, "worktree": wRep} {
			if rep.EntriesTotal != 2 || rep.BlobsChecked != 1 || rep.SymlinksChecked != 1 || len(rep.Findings) != 0 {
				t.Fatalf("%s unexpected report for external symlink: %+v", name, rep)
			}
		}
	})
}
