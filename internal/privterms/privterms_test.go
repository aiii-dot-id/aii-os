package privterms

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := cleanGitCmd(dir, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func stageSymlinkBlob(t *testing.T, dir, rel, target string) {
	t.Helper()
	cmd := cleanGitCmd(dir, "hash-object", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(target)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git hash-object failed: %v\n%s", err, out)
	}
	oid := strings.TrimSpace(string(out))
	runGit(t, dir, "update-index", "--add", "--cacheinfo", "120000,"+oid+","+rel)
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	return initTestRepoAt(t, t.TempDir())
}

func initTestRepoAt(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Test User")
	runGit(t, dir, "config", "user.email", "test@example.invalid")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	return dir
}

func writeRepoFile(t *testing.T, repo, rel string, content []byte, perm os.FileMode) {
	t.Helper()
	p := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, content, perm); err != nil {
		t.Fatal(err)
	}
}

func syntheticTerms(t *testing.T) *Set {
	t.Helper()
	terms, err := Parse("# fictional\nword:Zorvath\nsub:/srv/never-real/\n")
	if err != nil {
		t.Fatal(err)
	}
	return terms
}

func writeTestManifest(t *testing.T, entries map[string]ManifestEntry) *Manifest {
	t.Helper()
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), ManifestFileName)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	return m
}

func singleRepoManifest(t *testing.T, role, side, repo string) *Manifest {
	t.Helper()
	e := ManifestEntry{Kind: role}
	if side == SidePublic {
		e.PublicRepo = repo
	} else {
		e.Repo = repo
	}
	return writeTestManifest(t, map[string]ManifestEntry{role: e})
}

func TestPublicDocsRefusedAndHostExcludesDocs(t *testing.T) {
	repoHost := initTestRepo(t)
	writeRepoFile(t, repoHost, "README.md", []byte("clean readme\n"), 0o644)
	writeRepoFile(t, repoHost, "docs/guide.md", []byte("mentions Zorvath here\n"), 0o644)
	runGit(t, repoHost, "add", ".")
	runGit(t, repoHost, "commit", "-m", "init host")

	repoSDK := initTestRepo(t)
	writeRepoFile(t, repoSDK, "README.md", []byte("clean readme\n"), 0o644)
	writeRepoFile(t, repoSDK, "docs/guide.md", []byte("mentions Zorvath here\n"), 0o644)
	runGit(t, repoSDK, "add", ".")
	runGit(t, repoSDK, "commit", "-m", "init sdk")

	manifest := writeTestManifest(t, map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: repoHost},
		"sdk":       {Kind: "sdk", Repo: repoSDK},
	})
	terms := syntheticTerms(t)

	pubRep, err := ScanCommit(repoSDK, "HEAD", "sdk", SidePrivate, ProfilePublic, manifest, 1, terms)
	if err != nil {
		t.Fatalf("public scan error: %v", err)
	}
	if pubRep.EntriesTotal != 2 || pubRep.BlobsChecked != 2 || pubRep.BlobsExcluded != 0 {
		t.Fatalf("public counts = %+v", pubRep)
	}
	want := []string{"docs/guide.md:1 contains private term #1 (word)"}
	if !slices.Equal(pubRep.Findings, want) {
		t.Fatalf("public findings = %q, want %q", pubRep.Findings, want)
	}
	for _, f := range pubRep.Findings {
		if strings.Contains(f, "Zorvath") {
			t.Fatalf("finding leaked term: %s", f)
		}
	}

	hostRep, err := ScanCommit(repoHost, "HEAD", ProfileHost, SidePrivate, ProfileHost, manifest, 1, terms)
	if err != nil {
		t.Fatalf("host scan error: %v", err)
	}
	if hostRep.EntriesTotal != 2 || hostRep.BlobsChecked != 1 || hostRep.BlobsExcluded != 1 || len(hostRep.Findings) != 0 {
		t.Fatalf("host counts/findings = %+v", hostRep)
	}
}

func TestWorktreeCleanupAndDriftIsolation(t *testing.T) {
	terms := syntheticTerms(t)

	t.Run("worktree_cleanup_cannot_hide_committed_term", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "a.go", []byte("package a\n// Zorvath\n"), 0o644)
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "dirty commit")
		dirtySHA := runGit(t, repo, "rev-parse", "HEAD")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		writeRepoFile(t, repo, "a.go", []byte("package a\n// clean\n"), 0o644)
		rep, err := ScanCommit(repo, dirtySHA, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		want := []string{"a.go:2 contains private term #1 (word)"}
		if !slices.Equal(rep.Findings, want) {
			t.Fatalf("cleaned worktree findings = %q, want %q", rep.Findings, want)
		}

		if err := os.Remove(filepath.Join(repo, "a.go")); err != nil {
			t.Fatal(err)
		}
		rep2, err := ScanCommit(repo, dirtySHA, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit after delete err: %v", err)
		}
		if !slices.Equal(rep2.Findings, want) {
			t.Fatalf("deleted worktree findings = %q, want %q", rep2.Findings, want)
		}
	})

	t.Run("worktree_drift_cannot_poison_clean_commit", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "a.go", []byte("package a\n// clean\n"), 0o644)
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "clean commit")
		cleanSHA := runGit(t, repo, "rev-parse", "HEAD")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		writeRepoFile(t, repo, "a.go", []byte("package a\n// /srv/never-real/x\n"), 0o644)
		commitRep, err := ScanCommit(repo, cleanSHA, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		if len(commitRep.Findings) != 0 {
			t.Fatalf("clean commit findings = %q, want empty", commitRep.Findings)
		}

		wtRep, err := ScanWorktree(repo, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanWorktree err: %v", err)
		}
		want := []string{"a.go:2 contains private term #2 (sub)"}
		if !slices.Equal(wtRep.Findings, want) {
			t.Fatalf("dirty worktree findings = %q, want %q", wtRep.Findings, want)
		}
	})
}

func TestSmallPublicRepoUnder1000Files(t *testing.T) {
	repo := initTestRepo(t)
	for _, name := range []string{"a.go", "b.go", "c.md", "docs/d.md", "sub/e.txt"} {
		writeRepoFile(t, repo, name, []byte("clean "+name+"\n"), 0o644)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "five clean files")
	m := singleRepoManifest(t, "sdk", SidePublic, repo)

	terms := syntheticTerms(t)
	defMin, err := DefaultMinFiles(ProfilePublic)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := ScanCommit(repo, "HEAD", "sdk", SidePublic, ProfilePublic, m, defMin, terms)
	if err != nil {
		t.Fatalf("small public repo failed: %v", err)
	}
	if rep.EntriesTotal != 5 || rep.BlobsChecked != 5 || len(rep.Findings) != 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	writeRepoFile(t, repo, "sub/e.txt", []byte("has Zorvath\n"), 0o644)
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "dirty fifth file")
	rep2, err := ScanCommit(repo, "HEAD", "sdk", SidePublic, ProfilePublic, m, defMin, terms)
	if err != nil {
		t.Fatalf("dirty small public repo err: %v", err)
	}
	want := []string{"sub/e.txt:1 contains private term #1 (word)"}
	if !slices.Equal(rep2.Findings, want) {
		t.Fatalf("findings = %q, want %q", rep2.Findings, want)
	}
}

func TestMovingRefPinsCommitToItsOwnTree(t *testing.T) {
	repo := initTestRepo(t)
	writeRepoFile(t, repo, "f.txt", []byte("clean commit A\n"), 0o644)
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "commit A")
	commitA := runGit(t, repo, "rev-parse", "HEAD")
	treeA := runGit(t, repo, "rev-parse", commitA+"^{tree}")
	runGit(t, repo, "branch", "moving", commitA)

	writeRepoFile(t, repo, "f.txt", []byte("Zorvath in commit B\n"), 0o644)
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "commit B")
	commitB := runGit(t, repo, "rev-parse", "HEAD")
	m := singleRepoManifest(t, "sdk", SidePrivate, repo)

	moved := false
	rep, err := scanCommitWithHook(repo, "refs/heads/moving", "sdk", SidePrivate, ProfilePublic, m, 1, syntheticTerms(t), func(resolved string) error {
		if resolved != commitA {
			t.Fatalf("resolved commit = %s, want %s", resolved, commitA)
		}
		runGit(t, repo, "update-ref", "refs/heads/moving", commitB)
		moved = true
		return nil
	})
	if err != nil {
		t.Fatalf("moving-ref scan error: %v", err)
	}
	if !moved {
		t.Fatal("afterCommitResolve hook did not run")
	}
	if rep.Commit != commitA || rep.Tree != treeA {
		t.Fatalf("got commit=%s tree=%s, want commit=%s tree=%s", rep.Commit, rep.Tree, commitA, treeA)
	}
	if len(rep.Findings) != 0 {
		t.Fatalf("commit A should have 0 findings, got %q (scanned commit B tree?)", rep.Findings)
	}
}

func TestMixedModeTreeReconcilesAndScansSymlinkWithoutFollowing(t *testing.T) {
	terms := syntheticTerms(t)

	extDir := t.TempDir()
	extDirty := filepath.Join(extDir, "secret-target.txt")
	if err := os.WriteFile(extDirty, []byte("Zorvath outside repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("safe_symlink_not_followed_and_counts_reconcile", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "plain.txt", []byte("hello\n"), 0o644)
		writeRepoFile(t, repo, "run.sh", []byte("#!/bin/sh\necho ok\n"), 0o755)
		writeRepoFile(t, repo, "bin.dat", []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o644)
		writeRepoFile(t, repo, "docs/internal.md", []byte("Zorvath in internal docs\n"), 0o644)
		runGit(t, repo, "add", ".")
		stageSymlinkBlob(t, repo, "safe-link", extDirty)
		runGit(t, repo, "commit", "-m", "mixed mode tree")
		m := singleRepoManifest(t, ProfileHost, SidePrivate, repo)

		rep, err := ScanCommit(repo, "HEAD", ProfileHost, SidePrivate, ProfileHost, m, 1, terms)
		if err != nil {
			t.Fatalf("mixed mode host scan error: %v", err)
		}
		if rep.EntriesTotal != 5 || rep.BlobsChecked != 2 || rep.BlobsBinary != 1 || rep.BlobsExcluded != 1 ||
			rep.SymlinksChecked != 1 || rep.SymlinksExcluded != 0 || rep.Gitlinks != 0 {
			t.Fatalf("unexpected counts: %+v", rep)
		}
		if len(rep.Findings) != 0 {
			t.Fatalf("symlink was followed into external file: %q", rep.Findings)
		}
	})

	t.Run("dirty_symlink_target_text_refused", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "plain.txt", []byte("hello\n"), 0o644)
		runGit(t, repo, "add", ".")
		stageSymlinkBlob(t, repo, "bad-link", "/opt/Zorvath/tool")
		runGit(t, repo, "commit", "-m", "dirty symlink target")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		rep, err := ScanCommit(repo, "HEAD", "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		if rep.EntriesTotal != 2 || rep.BlobsChecked != 1 || rep.SymlinksChecked != 1 {
			t.Fatalf("unexpected counts: %+v", rep)
		}
		want := []string{"bad-link:1 contains private term #1 (word)"}
		if !slices.Equal(rep.Findings, want) {
			t.Fatalf("symlink findings = %q, want %q", rep.Findings, want)
		}
	})

	t.Run("gitlink_counted_and_refused_fail_closed", func(t *testing.T) {
		sub := initTestRepo(t)
		writeRepoFile(t, sub, "sub.txt", []byte("submodule\n"), 0o644)
		runGit(t, sub, "add", ".")
		runGit(t, sub, "commit", "-m", "sub init")
		subOID := runGit(t, sub, "rev-parse", "HEAD")

		repo := initTestRepo(t)
		writeRepoFile(t, repo, "plain.txt", []byte("hello\n"), 0o644)
		runGit(t, repo, "add", "plain.txt")
		runGit(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+subOID+",vendor/submod")
		runGit(t, repo, "commit", "-m", "with gitlink")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		rep, err := ScanCommit(repo, "HEAD", "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err == nil {
			t.Fatalf("expected fail-closed refusal on gitlink, got nil (rep=%+v)", rep)
		}
		if !strings.Contains(err.Error(), "vendor/submod") {
			t.Fatalf("gitlink error %q did not name path", err)
		}
		if rep == nil || rep.EntriesTotal != 2 || rep.BlobsChecked != 1 || rep.Gitlinks != 1 {
			t.Fatalf("unexpected gitlink report: %+v", rep)
		}
	})
}

func TestBinaryOnlyTreeAndNonPositiveMinFilesRefused(t *testing.T) {
	terms := syntheticTerms(t)

	binRepo := initTestRepo(t)
	writeRepoFile(t, binRepo, "a.bin", []byte{0x00, 0x01, 0x02, 0x03}, 0o644)
	writeRepoFile(t, binRepo, "b.bin", []byte{'A', 0x00, 'B'}, 0o644)
	runGit(t, binRepo, "add", ".")
	runGit(t, binRepo, "commit", "-m", "binary only")
	binManifest := singleRepoManifest(t, "sdk", SidePrivate, binRepo)

	for _, minFiles := range []int{1, 0, -1} {
		rep, err := ScanCommit(binRepo, "HEAD", "sdk", SidePrivate, ProfilePublic, binManifest, minFiles, terms)
		if err == nil {
			t.Fatalf("binary-only tree with minFiles=%d succeeded (rep=%+v), want refusal", minFiles, rep)
		}
	}

	txtRepo := initTestRepo(t)
	writeRepoFile(t, txtRepo, "ok.txt", []byte("clean text\n"), 0o644)
	runGit(t, txtRepo, "add", ".")
	runGit(t, txtRepo, "commit", "-m", "text")
	txtManifest := singleRepoManifest(t, "sdk", SidePrivate, txtRepo)

	for _, minFiles := range []int{0, -1} {
		if _, err := ScanCommit(txtRepo, "HEAD", "sdk", SidePrivate, ProfilePublic, txtManifest, minFiles, terms); err == nil {
			t.Fatalf("text tree with minFiles=%d succeeded, want refusal", minFiles)
		}
	}
}

func TestCommitAndWorktreeEnumerationParityByPathList(t *testing.T) {
	buildFixture := func(t *testing.T) string {
		t.Helper()
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "README.md", []byte("clean\n"), 0o644)
		writeRepoFile(t, repo, "cmd/app/main.go", []byte("package main\n"), 0o644)
		writeRepoFile(t, repo, "scripts/run.sh", []byte("#!/bin/sh\n"), 0o755)
		writeRepoFile(t, repo, "assets/icon.bin", []byte{0x00, 0x01, 0x02}, 0o644)
		writeRepoFile(t, repo, "docs/internal.md", []byte("internal doc\n"), 0o644)
		if runtime.GOOS != "windows" {
			writeRepoFile(t, repo, `sub/literal\backslash.txt`, []byte("unix backslash filename\n"), 0o644)
			if err := os.Symlink("README.md", filepath.Join(repo, "link-to-readme")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(t.TempDir(), "safe", "target"), filepath.Join(repo, "dangling-link")); err != nil {
				t.Fatal(err)
			}
		}
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "parity fixture")
		return repo
	}

	repoHost := buildFixture(t)
	repoSDK := buildFixture(t)
	manifest := writeTestManifest(t, map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: repoHost},
		"sdk":       {Kind: "sdk", Repo: repoSDK},
	})
	terms := syntheticTerms(t)

	for _, tc := range []struct {
		repo           string
		role           string
		profile        string
		wantBlobsUnix  int
		wantBlobsWin   int
		wantExcluded   int
		wantSymlinksUx int
	}{
		{repoHost, ProfileHost, ProfileHost, 4, 3, 1, 2},
		{repoSDK, "sdk", ProfilePublic, 5, 4, 0, 2},
	} {
		cRep, err := ScanCommit(tc.repo, "HEAD", tc.role, SidePrivate, tc.profile, manifest, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit(%s): %v", tc.profile, err)
		}
		wRep, err := ScanWorktree(tc.repo, tc.role, SidePrivate, tc.profile, manifest, 1, terms)
		if err != nil {
			t.Fatalf("ScanWorktree(%s): %v", tc.profile, err)
		}
		if !slices.Equal(cRep.CheckedPaths, wRep.CheckedPaths) {
			t.Fatalf("profile %s path list mismatch:\ncommit:   %q\nworktree: %q", tc.profile, cRep.CheckedPaths, wRep.CheckedPaths)
		}
		if cRep.EntriesTotal != wRep.EntriesTotal || cRep.BlobsChecked != wRep.BlobsChecked ||
			cRep.BlobsBinary != wRep.BlobsBinary || cRep.BlobsExcluded != wRep.BlobsExcluded ||
			cRep.SymlinksChecked != wRep.SymlinksChecked || cRep.SymlinksExcluded != wRep.SymlinksExcluded {
			t.Fatalf("profile %s counts mismatch:\ncommit:   %+v\nworktree: %+v", tc.profile, cRep, wRep)
		}
		if runtime.GOOS != "windows" {
			if cRep.SymlinksChecked != tc.wantSymlinksUx || wRep.SymlinksChecked != tc.wantSymlinksUx {
				t.Fatalf("profile %s SymlinksChecked commit=%d worktree=%d, want %d", tc.profile, cRep.SymlinksChecked, wRep.SymlinksChecked, tc.wantSymlinksUx)
			}
			if cRep.BlobsChecked != tc.wantBlobsUnix || wRep.BlobsChecked != tc.wantBlobsUnix {
				t.Fatalf("profile %s BlobsChecked commit=%d worktree=%d, want %d", tc.profile, cRep.BlobsChecked, wRep.BlobsChecked, tc.wantBlobsUnix)
			}
			for _, must := range []string{`sub/literal\backslash.txt`, "link-to-readme", "dangling-link"} {
				if !slices.Contains(wRep.CheckedPaths, must) {
					t.Fatalf("profile %s worktree missed %q: %q", tc.profile, must, wRep.CheckedPaths)
				}
			}
		} else {
			if cRep.BlobsChecked != tc.wantBlobsWin || wRep.BlobsChecked != tc.wantBlobsWin {
				t.Fatalf("profile %s BlobsChecked commit=%d worktree=%d, want %d", tc.profile, cRep.BlobsChecked, wRep.BlobsChecked, tc.wantBlobsWin)
			}
		}
		if cRep.BlobsExcluded != tc.wantExcluded {
			t.Fatalf("profile %s BlobsExcluded=%d, want %d", tc.profile, cRep.BlobsExcluded, tc.wantExcluded)
		}
	}
}

func TestAllowExceptionBoundToManifestRepositoryAndSide(t *testing.T) {
	makeRepo := func(t *testing.T, label string) string {
		t.Helper()
		r := initTestRepo(t)
		writeRepoFile(t, r, "shared/note.go", []byte("package s\n// Zorvath in "+label+"\n"), 0o644)
		writeRepoFile(t, r, "docs/guide.md", []byte("Zorvath in docs of "+label+"\n"), 0o644)
		runGit(t, r, "add", ".")
		runGit(t, r, "commit", "-m", "init "+label)
		return r
	}

	repoHostPriv := makeRepo(t, "host-priv")
	repoHostPub := makeRepo(t, "host-pub")
	repoSDKPriv := makeRepo(t, "sdk-priv")
	repoSDKPub := makeRepo(t, "sdk-pub")

	manifest := writeTestManifest(t, map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: repoHostPriv, PublicRepo: repoHostPub},
		"sdk":       {Kind: "sdk", Repo: repoSDKPriv, PublicRepo: repoSDKPub},
	})

	hostAllowTerms, err := Parse("word:Zorvath\nallow:shared/note.go:Zorvath\n")
	if err != nil {
		t.Fatal(err)
	}
	if hostAllowTerms.AllowCount() != 1 {
		t.Fatalf("AllowCount = %d, want 1", hostAllowTerms.AllowCount())
	}

	repHostPriv, err := ScanCommit(repoHostPriv, "HEAD", ProfileHost, SidePrivate, ProfileHost, manifest, 1, hostAllowTerms)
	if err != nil || len(repHostPriv.Findings) != 0 {
		t.Fatalf("host:private with host allow failed: rep=%+v err=%v", repHostPriv, err)
	}
	if repHostPriv.RepoID != "host:private" || repHostPriv.Side != SidePrivate || repHostPriv.ManifestSHA256 != manifest.SHA256() {
		t.Fatalf("unexpected host:private binding metadata: %+v", repHostPriv)
	}

	if _, err := ScanCommit(repoHostPub, "HEAD", ProfileHost, SidePublic, ProfileHost, manifest, 1, hostAllowTerms); err == nil {
		t.Fatal("host:public accepted ProfileHost, want fail-closed refusal")
	}

	if _, err := ScanCommit(repoSDKPriv, "HEAD", "sdk", SidePrivate, ProfileHost, manifest, 1, hostAllowTerms); err == nil {
		t.Fatal("sdk:private accepted ProfileHost, want fail-closed refusal")
	}

	wantBoth := []string{
		"docs/guide.md:1 contains private term #1 (word)",
		"shared/note.go:2 contains private term #1 (word)",
	}
	for _, tc := range []struct {
		name, repo, role, side string
	}{
		{"host_public", repoHostPub, ProfileHost, SidePublic},
		{"sdk_private", repoSDKPriv, "sdk", SidePrivate},
		{"sdk_public", repoSDKPub, "sdk", SidePublic},
	} {
		rep, err := ScanCommit(tc.repo, "HEAD", tc.role, tc.side, ProfilePublic, manifest, 1, hostAllowTerms)
		if err != nil {
			t.Fatalf("%s scan err: %v", tc.name, err)
		}
		if !slices.Equal(rep.Findings, wantBoth) {
			t.Fatalf("%s leaked host:private allow: got %q, want %q", tc.name, rep.Findings, wantBoth)
		}
	}

	sdkPrivAllow, err := Parse("word:Zorvath\nallow-repo:sdk:private:shared/note.go:Zorvath\nallow-repo:sdk:private:docs/guide.md:Zorvath\n")
	if err != nil {
		t.Fatal(err)
	}
	repSDKPriv, err := ScanCommit(repoSDKPriv, "HEAD", "sdk", SidePrivate, ProfilePublic, manifest, 1, sdkPrivAllow)
	if err != nil || len(repSDKPriv.Findings) != 0 {
		t.Fatalf("sdk:private with sdk:private allow failed: rep=%+v err=%v", repSDKPriv, err)
	}
	repSDKPubFromPrivAllow, err := ScanCommit(repoSDKPub, "HEAD", "sdk", SidePublic, ProfilePublic, manifest, 1, sdkPrivAllow)
	if err != nil {
		t.Fatalf("sdk:public scan err: %v", err)
	}
	if !slices.Equal(repSDKPubFromPrivAllow.Findings, wantBoth) {
		t.Fatalf("sdk:private allow leaked to sdk:public: got %q, want %q", repSDKPubFromPrivAllow.Findings, wantBoth)
	}

	sdkPubAllow, err := Parse("word:Zorvath\nallow-repo:sdk:public:shared/note.go:Zorvath\nallow-repo:sdk:public:docs/guide.md:Zorvath\n")
	if err != nil {
		t.Fatal(err)
	}
	repSDKPub, err := ScanCommit(repoSDKPub, "HEAD", "sdk", SidePublic, ProfilePublic, manifest, 1, sdkPubAllow)
	if err != nil || len(repSDKPub.Findings) != 0 {
		t.Fatalf("sdk:public with sdk:public allow failed: rep=%+v err=%v", repSDKPub, err)
	}
	repSDKPrivFromPubAllow, err := ScanCommit(repoSDKPriv, "HEAD", "sdk", SidePrivate, ProfilePublic, manifest, 1, sdkPubAllow)
	if err != nil {
		t.Fatalf("sdk:private scan err: %v", err)
	}
	if !slices.Equal(repSDKPrivFromPubAllow.Findings, wantBoth) {
		t.Fatalf("sdk:public allow leaked to sdk:private: got %q, want %q", repSDKPrivFromPubAllow.Findings, wantBoth)
	}

	for _, tc := range []struct {
		name, repo, role, side string
		terms                  *Set
	}{
		{"sdk_private_claimed_as_host_private", repoSDKPriv, ProfileHost, SidePrivate, hostAllowTerms},
		{"host_private_claimed_as_sdk_private", repoHostPriv, "sdk", SidePrivate, sdkPrivAllow},
		{"host_public_claimed_as_host_private", repoHostPub, ProfileHost, SidePrivate, hostAllowTerms},
		{"host_private_claimed_as_host_public", repoHostPriv, ProfileHost, SidePublic, hostAllowTerms},
		{"sdk_public_claimed_as_sdk_private", repoSDKPub, "sdk", SidePrivate, sdkPrivAllow},
		{"sdk_private_claimed_as_sdk_public", repoSDKPriv, "sdk", SidePublic, sdkPubAllow},
		{"unregistered_role", repoSDKPriv, "unregistered-role", SidePrivate, hostAllowTerms},
		{"invalid_side", repoSDKPriv, "sdk", "mirror", hostAllowTerms},
	} {
		if _, err := ScanCommit(tc.repo, "HEAD", tc.role, tc.side, ProfilePublic, manifest, 1, tc.terms); err == nil {
			t.Fatalf("%s accepted, want fail-closed refusal", tc.name)
		}
	}

	wtHost := filepath.Join(t.TempDir(), "wt-host")
	runGit(t, repoHostPriv, "worktree", "add", "--detach", wtHost, "HEAD")
	if rep, err := ScanCommit(wtHost, "HEAD", ProfileHost, SidePrivate, ProfileHost, manifest, 1, hostAllowTerms); err != nil || len(rep.Findings) != 0 {
		t.Fatalf("linked worktree commit scan of host:private failed: rep=%+v err=%v", rep, err)
	}
	if rep, err := ScanWorktree(wtHost, ProfileHost, SidePrivate, ProfileHost, manifest, 1, hostAllowTerms); err != nil || len(rep.Findings) != 0 {
		t.Fatalf("linked worktree scan of host:private failed: rep=%+v err=%v", rep, err)
	}
	wtSDK := filepath.Join(t.TempDir(), "wt-sdk")
	runGit(t, repoSDKPriv, "worktree", "add", "--detach", wtSDK, "HEAD")
	if _, err := ScanCommit(wtSDK, "HEAD", ProfileHost, SidePrivate, ProfilePublic, manifest, 1, hostAllowTerms); !errors.Is(err, ErrRepoMismatch) {
		t.Fatalf("linked worktree of sdk:private commit scan as host:private err=%v, want ErrRepoMismatch", err)
	}
	if _, err := ScanWorktree(wtSDK, ProfileHost, SidePrivate, ProfileHost, manifest, 1, hostAllowTerms); !errors.Is(err, ErrRepoMismatch) {
		t.Fatalf("linked worktree of sdk:private worktree scan as host:private err=%v, want ErrRepoMismatch", err)
	}
	if _, err := ScanWorktree(repoHostPub, ProfileHost, SidePrivate, ProfileHost, manifest, 1, hostAllowTerms); !errors.Is(err, ErrRepoMismatch) {
		t.Fatalf("host:public worktree scan as host:private err=%v, want ErrRepoMismatch", err)
	}
	if _, err := ScanWorktree(repoHostPub, ProfileHost, SidePublic, ProfileHost, manifest, 1, hostAllowTerms); err == nil {
		t.Fatal("host:public worktree scan accepted ProfileHost, want fail-closed refusal")
	}
	wtPubRep, err := ScanWorktree(repoHostPub, ProfileHost, SidePublic, ProfilePublic, manifest, 1, hostAllowTerms)
	if err != nil {
		t.Fatalf("host:public worktree scan err: %v", err)
	}
	if !slices.Equal(wtPubRep.Findings, wantBoth) {
		t.Fatalf("host:public worktree scan leaked host:private exemption: got %q, want %q", wtPubRep.Findings, wantBoth)
	}
	unboundRep, err := ScanWorktreeUnbound(repoHostPriv, 1, hostAllowTerms)
	if err != nil {
		t.Fatalf("ScanWorktreeUnbound err: %v", err)
	}
	if !slices.Equal(unboundRep.Findings, wantBoth) {
		t.Fatalf("ScanWorktreeUnbound granted private exemption: got %q, want %q", unboundRep.Findings, wantBoth)
	}
	if _, err := ScanWorktree(repoHostPriv, ProfileHost, SidePrivate, ProfileHost, nil, 1, hostAllowTerms); err == nil {
		t.Fatal("ScanWorktree with nil manifest accepted, want fail-closed refusal")
	}

	absentSibling := filepath.Join(t.TempDir(), "not-cloned-on-this-host")
	manifestWithAbsent := writeTestManifest(t, map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: repoHostPriv, PublicRepo: absentSibling},
	})
	if rep, err := ScanCommit(repoHostPriv, "HEAD", ProfileHost, SidePrivate, ProfileHost, manifestWithAbsent, 1, hostAllowTerms); err != nil || len(rep.Findings) != 0 {
		t.Fatalf("manifest with absent sibling failed: rep=%+v err=%v", rep, err)
	}
	nonGitSibling := t.TempDir()
	manifestIndetNonGit := writeTestManifest(t, map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: repoHostPriv, PublicRepo: nonGitSibling},
	})
	if _, err := ScanCommit(repoHostPriv, "HEAD", ProfileHost, SidePrivate, ProfileHost, manifestIndetNonGit, 1, hostAllowTerms); !errors.Is(err, ErrManifestIndeterminate) {
		t.Fatalf("non-Git existing sibling err=%v, want ErrManifestIndeterminate", err)
	}

	if runtime.GOOS != "windows" {
		aliasPath := filepath.Join(t.TempDir(), "alias-host")
		if err := os.Symlink(repoHostPriv, aliasPath); err != nil {
			t.Fatal(err)
		}
		ambig := writeTestManifest(t, map[string]ManifestEntry{
			ProfileHost: {Kind: "host", Repo: repoHostPriv, PublicRepo: aliasPath},
		})
		if _, err := ScanCommit(repoHostPriv, "HEAD", ProfileHost, SidePrivate, ProfilePublic, ambig, 1, hostAllowTerms); !errors.Is(err, ErrManifestAmbiguous) {
			t.Fatalf("ambiguous manifest err=%v, want ErrManifestAmbiguous", err)
		}

		danglingSibling := filepath.Join(t.TempDir(), "dangling-sibling")
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing-target"), danglingSibling); err != nil {
			t.Fatal(err)
		}
		manifestIndetDangling := writeTestManifest(t, map[string]ManifestEntry{
			ProfileHost: {Kind: "host", Repo: repoHostPriv, PublicRepo: danglingSibling},
		})
		if _, err := ScanCommit(repoHostPriv, "HEAD", ProfileHost, SidePrivate, ProfileHost, manifestIndetDangling, 1, hostAllowTerms); !errors.Is(err, ErrManifestIndeterminate) {
			t.Fatalf("dangling-symlink sibling err=%v, want ErrManifestIndeterminate", err)
		}
	}
}

func TestToolsRepositoryBoundByManifestPositionAndReservedKeyRefused(t *testing.T) {
	terms := syntheticTerms(t)

	hostRepo := initTestRepo(t)
	writeRepoFile(t, hostRepo, "README.md", []byte("clean\n"), 0o644)
	runGit(t, hostRepo, "add", ".")
	runGit(t, hostRepo, "commit", "-m", "host")

	badManifestPath := filepath.Join(t.TempDir(), ManifestFileName)
	badRaw, err := json.Marshal(map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: hostRepo},
		RoleTools:   {Kind: "tools", Repo: t.TempDir()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badManifestPath, badRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(badManifestPath); err == nil {
		t.Fatal("LoadManifest accepted reserved \"tools\" key in sources.json, want refusal")
	}

	manifestJSON, err := json.MarshalIndent(map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: hostRepo},
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	manifestJSON = append(manifestJSON, '\n')

	realToolsDir := initTestRepoAt(t, filepath.Join(t.TempDir(), "aii-release-tools"))
	writeRepoFile(t, realToolsDir, "cut/script.sh", []byte("#!/bin/sh\necho old\n"), 0o755)
	runGit(t, realToolsDir, "add", ".")
	runGit(t, realToolsDir, "commit", "-m", "before manifest")
	revBeforeManifest := runGit(t, realToolsDir, "rev-parse", "HEAD")

	writeRepoFile(t, realToolsDir, ManifestFileName, manifestJSON, 0o644)
	writeRepoFile(t, realToolsDir, "cut/script.sh", []byte("#!/bin/sh\necho clean\n"), 0o755)
	runGit(t, realToolsDir, "add", ".")
	runGit(t, realToolsDir, "commit", "-m", "with exact manifest")
	revWithManifest := runGit(t, realToolsDir, "rev-parse", "HEAD")

	manifest, err := LoadManifest(filepath.Join(realToolsDir, ManifestFileName))
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	impostorDiffBlob := initTestRepoAt(t, filepath.Join(t.TempDir(), "aii-release-tools"))
	otherJSON, err := json.Marshal(map[string]ManifestEntry{
		ProfileHost: {Kind: "host", Repo: hostRepo},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, impostorDiffBlob, ManifestFileName, otherJSON, 0o644)
	writeRepoFile(t, impostorDiffBlob, "cut/script.sh", []byte("#!/bin/sh\necho impostor\n"), 0o755)
	runGit(t, impostorDiffBlob, "add", ".")
	runGit(t, impostorDiffBlob, "commit", "-m", "impostor different manifest bytes")
	impostorDiffRev := runGit(t, impostorDiffBlob, "rev-parse", "HEAD")

	impostorNoManifest := initTestRepoAt(t, filepath.Join(t.TempDir(), "aii-release-tools"))
	writeRepoFile(t, impostorNoManifest, "cut/script.sh", []byte("#!/bin/sh\necho none\n"), 0o755)
	runGit(t, impostorNoManifest, "add", ".")
	runGit(t, impostorNoManifest, "commit", "-m", "impostor no manifest")
	impostorNoRev := runGit(t, impostorNoManifest, "rev-parse", "HEAD")

	rep, err := ScanCommit(realToolsDir, revWithManifest, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms)
	if err != nil {
		t.Fatalf("ScanCommit on real tools rev failed: %v", err)
	}
	if rep.Role != RoleTools || rep.Side != SidePrivate || rep.RepoID != "tools:private" ||
		rep.ManifestSHA256 != manifest.SHA256() || len(rep.Findings) != 0 {
		t.Fatalf("unexpected tools report: %+v", rep)
	}

	repFromSub, err := ScanCommit(filepath.Join(realToolsDir, "cut"), revWithManifest, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms)
	if err != nil {
		t.Fatalf("ScanCommit from tools subdir failed: %v", err)
	}
	if repFromSub.Role != rep.Role || repFromSub.Side != rep.Side || repFromSub.RepoID != rep.RepoID ||
		repFromSub.ManifestSHA256 != rep.ManifestSHA256 || repFromSub.CanonicalCommon != rep.CanonicalCommon ||
		repFromSub.Commit != rep.Commit || repFromSub.Tree != rep.Tree ||
		repFromSub.EntriesTotal != rep.EntriesTotal || repFromSub.BlobsChecked != rep.BlobsChecked ||
		!slices.Equal(repFromSub.CheckedPaths, rep.CheckedPaths) || !slices.Equal(repFromSub.Findings, rep.Findings) {
		t.Fatalf("tools subdir scan diverged from root scan:\nsub=%+v\nroot=%+v", repFromSub, rep)
	}

	writeRepoFile(t, realToolsDir, "sub/"+ManifestFileName, otherJSON, 0o644)
	runGit(t, realToolsDir, "add", ".")
	runGit(t, realToolsDir, "commit", "-m", "add decoy subdir manifest")
	revWithSubDecoy := runGit(t, realToolsDir, "rev-parse", "HEAD")

	repRootDecoy, err := ScanCommit(realToolsDir, revWithSubDecoy, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms)
	if err != nil {
		t.Fatalf("ScanCommit root with subdir decoy manifest failed: %v", err)
	}
	repSubDecoy, err := ScanCommit(filepath.Join(realToolsDir, "sub"), revWithSubDecoy, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms)
	if err != nil {
		t.Fatalf("ScanCommit subdir with its own decoy sources.json failed: %v", err)
	}
	if repSubDecoy.ManifestSHA256 != manifest.SHA256() || repSubDecoy.ManifestSHA256 != repRootDecoy.ManifestSHA256 ||
		repSubDecoy.Commit != repRootDecoy.Commit || repSubDecoy.Tree != repRootDecoy.Tree ||
		!slices.Equal(repSubDecoy.CheckedPaths, repRootDecoy.CheckedPaths) || !slices.Equal(repSubDecoy.Findings, repRootDecoy.Findings) {
		t.Fatalf("subdir with decoy sources.json diverged from root:\nsub=%+v\nroot=%+v", repSubDecoy, repRootDecoy)
	}

	writeRepoFile(t, impostorDiffBlob, "sub/"+ManifestFileName, manifestJSON, 0o644)
	runGit(t, impostorDiffBlob, "add", ".")
	runGit(t, impostorDiffBlob, "commit", "-m", "impostor subdir matching manifest")
	impostorDiffSubRev := runGit(t, impostorDiffBlob, "rev-parse", "HEAD")
	if _, err := ScanCommit(filepath.Join(impostorDiffBlob, "sub"), impostorDiffSubRev, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms); !errors.Is(err, ErrToolsManifestMismatch) {
		t.Fatalf("impostor subdir with matching sources.json (wrong root) err=%v, want ErrToolsManifestMismatch", err)
	}

	writeRepoFile(t, impostorNoManifest, "sub/"+ManifestFileName, manifestJSON, 0o644)
	runGit(t, impostorNoManifest, "add", ".")
	runGit(t, impostorNoManifest, "commit", "-m", "impostor subdir matching manifest without root manifest")
	impostorNoSubRev := runGit(t, impostorNoManifest, "rev-parse", "HEAD")
	if _, err := ScanCommit(filepath.Join(impostorNoManifest, "sub"), impostorNoSubRev, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms); !errors.Is(err, ErrToolsManifestMismatch) {
		t.Fatalf("impostor subdir with matching sources.json (missing root) err=%v, want ErrToolsManifestMismatch", err)
	}

	if _, err := ScanCommit(impostorDiffBlob, impostorDiffRev, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms); !errors.Is(err, ErrToolsManifestMismatch) {
		t.Fatalf("same-dirname impostor with different manifest bytes err=%v, want ErrToolsManifestMismatch", err)
	}
	if _, err := ScanCommit(impostorNoManifest, impostorNoRev, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms); !errors.Is(err, ErrToolsManifestMismatch) {
		t.Fatalf("same-dirname impostor without manifest err=%v, want ErrToolsManifestMismatch", err)
	}

	if _, err := ScanCommit(realToolsDir, revBeforeManifest, RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms); !errors.Is(err, ErrToolsManifestMismatch) {
		t.Fatalf("tools rev lacking manifest blob err=%v, want ErrToolsManifestMismatch", err)
	}

	if _, err := ScanCommit(realToolsDir, revWithManifest, RoleTools, SidePublic, ProfilePublic, manifest, 1, terms); err == nil {
		t.Fatal("tools:public accepted, want fail-closed refusal")
	}
	if _, err := ScanCommit(realToolsDir, revWithManifest, RoleTools, SidePrivate, ProfileHost, manifest, 1, terms); err == nil {
		t.Fatal("tools:private accepted ProfileHost, want fail-closed refusal")
	}

	writeRepoFile(t, hostRepo, ManifestFileName, manifestJSON, 0o644)
	runGit(t, hostRepo, "add", ".")
	runGit(t, hostRepo, "commit", "-m", "copied manifest into host")
	if _, err := ScanCommit(hostRepo, "HEAD", RoleTools, SidePrivate, ProfilePublic, manifest, 1, terms); !errors.Is(err, ErrManifestAmbiguous) {
		t.Fatalf("registered host repo claiming tools err=%v, want ErrManifestAmbiguous", err)
	}

	writeRepoFile(t, realToolsDir, "docs/note.md", []byte("Zorvath in tools\n"), 0o644)
	runGit(t, realToolsDir, "add", ".")
	runGit(t, realToolsDir, "commit", "-m", "dirty tools note")
	dirtyToolsRev := runGit(t, realToolsDir, "rev-parse", "HEAD")

	hostAllow, err := Parse("word:Zorvath\nallow:docs/note.md:Zorvath\n")
	if err != nil {
		t.Fatal(err)
	}
	repDirty, err := ScanCommit(realToolsDir, dirtyToolsRev, RoleTools, SidePrivate, ProfilePublic, manifest, 1, hostAllow)
	if err != nil {
		t.Fatalf("dirty tools scan err: %v", err)
	}
	wantFinding := []string{"docs/note.md:1 contains private term #1 (word)"}
	if !slices.Equal(repDirty.Findings, wantFinding) {
		t.Fatalf("host:private allow leaked into tools:private: got %q, want %q", repDirty.Findings, wantFinding)
	}
	toolsAllow, err := Parse("word:Zorvath\nallow-repo:tools:private:docs/note.md:Zorvath\n")
	if err != nil {
		t.Fatal(err)
	}
	repToolsAllowed, err := ScanCommit(realToolsDir, dirtyToolsRev, RoleTools, SidePrivate, ProfilePublic, manifest, 1, toolsAllow)
	if err != nil || len(repToolsAllowed.Findings) != 0 {
		t.Fatalf("tools:private explicit allow failed: rep=%+v err=%v", repToolsAllowed, err)
	}
}

func TestFailClosedErrorPaths(t *testing.T) {
	terms := syntheticTerms(t)
	repo := initTestRepo(t)
	writeRepoFile(t, repo, "a.txt", []byte("clean\n"), 0o644)
	writeRepoFile(t, repo, "sub/b.txt", []byte("clean\n"), 0o644)
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "one")
	m := singleRepoManifest(t, "sdk", SidePrivate, repo)

	if _, err := ScanWorktree(filepath.Join(repo, "sub"), "sdk", SidePrivate, ProfilePublic, m, 1, terms); err == nil {
		t.Fatal("ScanWorktree accepted working-tree subdirectory, want fail-closed refusal")
	}
	if _, err := ScanWorktreeUnbound(filepath.Join(repo, "sub"), 1, terms); err == nil {
		t.Fatal("ScanWorktreeUnbound accepted working-tree subdirectory, want fail-closed refusal")
	}

	if _, err := ScanCommit(repo, "HEAD", "sdk", SidePrivate, "unknown", m, 1, terms); err == nil {
		t.Fatal("unknown profile accepted")
	}
	if _, err := ScanCommit(repo, "refs/heads/does-not-exist", "sdk", SidePrivate, ProfilePublic, m, 1, terms); err == nil {
		t.Fatal("non-existent rev accepted")
	}
	if _, err := ScanCommit(repo, "HEAD", "sdk", SidePrivate, ProfilePublic, m, 1, nil); err == nil {
		t.Fatal("nil terms accepted")
	}
	if _, err := ScanCommit(repo, "HEAD", "sdk", SidePrivate, ProfilePublic, nil, 1, terms); err == nil {
		t.Fatal("nil manifest accepted")
	}
	if _, err := ScanCommit(repo, "HEAD", "not-in-manifest", SidePrivate, ProfilePublic, m, 1, terms); err == nil {
		t.Fatal("unregistered role accepted")
	}

	emptyRepo := initTestRepo(t)
	cmd := cleanGitCmd(emptyRepo, "commit", "--allow-empty", "-m", "empty")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("empty commit failed: %v\n%s", err, out)
	}
	emptyManifest := singleRepoManifest(t, "sdk", SidePrivate, emptyRepo)
	if _, err := ScanCommit(emptyRepo, "HEAD", "sdk", SidePrivate, ProfilePublic, emptyManifest, 1, terms); err == nil {
		t.Fatal("empty tree accepted")
	}

	if _, err := ParseFile(filepath.Join(t.TempDir(), "missing.txt")); err == nil {
		t.Fatal("missing terms file accepted")
	}
}

func TestReplaceObjectsIgnoredInCommitScan(t *testing.T) {
	terms := syntheticTerms(t)

	gitWithReplace := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	t.Run("commit_replace_ignored", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "file.txt", []byte("contains Zorvath\n"), 0o644)
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "dirty commit")
		dirtyCommit := runGit(t, repo, "rev-parse", "HEAD")

		writeRepoFile(t, repo, "file.txt", []byte("totally clean\n"), 0o644)
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "clean commit")
		cleanCommit := runGit(t, repo, "rev-parse", "HEAD")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		gitWithReplace(repo, "replace", dirtyCommit, cleanCommit)
		if shown := gitWithReplace(repo, "show", dirtyCommit+":file.txt"); shown != "totally clean" {
			t.Fatalf("expected active replace object, git show returned %q", shown)
		}

		rep, err := ScanCommit(repo, dirtyCommit, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		want := []string{"file.txt:1 contains private term #1 (word)"}
		if !slices.Equal(rep.Findings, want) {
			t.Fatalf("commit-replace hid finding: got %q, want %q", rep.Findings, want)
		}
	})

	t.Run("blob_replace_ignored", func(t *testing.T) {
		repo := initTestRepo(t)
		writeRepoFile(t, repo, "file.txt", []byte("contains Zorvath\n"), 0o644)
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "dirty commit")
		dirtyCommit := runGit(t, repo, "rev-parse", "HEAD")
		dirtyBlob := runGit(t, repo, "rev-parse", dirtyCommit+":file.txt")
		m := singleRepoManifest(t, "sdk", SidePrivate, repo)

		cmd := cleanGitCmd(repo, "hash-object", "-w", "--stdin")
		cmd.Stdin = strings.NewReader("clean replacement blob\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hash-object: %v\n%s", err, out)
		}
		cleanBlob := strings.TrimSpace(string(out))

		gitWithReplace(repo, "replace", dirtyBlob, cleanBlob)
		if shown := gitWithReplace(repo, "cat-file", "blob", dirtyBlob); shown != "clean replacement blob" {
			t.Fatalf("expected active blob replace object, got %q", shown)
		}

		rep, err := ScanCommit(repo, dirtyCommit, "sdk", SidePrivate, ProfilePublic, m, 1, terms)
		if err != nil {
			t.Fatalf("ScanCommit err: %v", err)
		}
		want := []string{"file.txt:1 contains private term #1 (word)"}
		if !slices.Equal(rep.Findings, want) {
			t.Fatalf("blob-replace hid finding: got %q, want %q", rep.Findings, want)
		}
	})
}

func TestScanWorktreeRefusesParentSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlink control runs on Unix hosts")
	}
	terms := syntheticTerms(t)

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "leak.txt"), []byte("Zorvath outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repo := initTestRepo(t)
	writeRepoFile(t, repo, "ok.txt", []byte("clean\n"), 0o644)
	writeRepoFile(t, repo, "sub/leak.txt", []byte("clean tracked\n"), 0o644)
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "init")

	if err := os.RemoveAll(filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}

	rep, err := ScanWorktreeUnbound(repo, 1, terms)
	if err == nil {
		t.Fatalf("expected refusal on symlink ancestor escape, got nil (rep=%+v)", rep)
	}
	if !strings.Contains(err.Error(), "symlink ancestor") {
		t.Fatalf("unexpected error for symlink ancestor escape: %v", err)
	}
	if rep != nil && len(rep.Findings) != 0 {
		t.Fatalf("scanner followed parent symlink outside checkout: %q", rep.Findings)
	}
}
