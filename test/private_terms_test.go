package test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/privterms"
)

func scanCheckoutWorktree(root, manifestPath string, hostMin, publicMin int, terms *privterms.Set) (*privterms.Report, error) {
	if strings.TrimSpace(manifestPath) == "" {
		return privterms.ScanWorktreeUnbound(root, publicMin, terms)
	}
	manifest, err := privterms.LoadManifest(manifestPath)
	if err != nil {
		return nil, err
	}
	if _, err := manifest.BindRepo(root, privterms.ProfileHost, privterms.SidePrivate); err == nil {
		return privterms.ScanWorktree(root, privterms.ProfileHost, privterms.SidePrivate, privterms.ProfileHost, manifest, hostMin, terms)
	} else if !errors.Is(err, privterms.ErrRepoMismatch) {
		return nil, err
	}
	if _, err := manifest.BindRepo(root, privterms.ProfileHost, privterms.SidePublic); err == nil {
		return privterms.ScanWorktree(root, privterms.ProfileHost, privterms.SidePublic, privterms.ProfilePublic, manifest, publicMin, terms)
	} else if !errors.Is(err, privterms.ErrRepoMismatch) {
		return nil, err
	}
	return privterms.ScanWorktreeUnbound(root, publicMin, terms)
}

// guard:tree
func TestNoPrivateTermInTheTree(t *testing.T) {
	file := os.Getenv("AII_PRIVATE_TERMS")
	if file == "" {
		t.Skip("AII_PRIVATE_TERMS names no terms file — a public build has none; the gate sets it")
	}
	src, err := os.ReadFile(file)
	if err != nil {
		t.Skipf("AII_PRIVATE_TERMS names a file this run cannot read (%v) — a public build has none; the gate sets it", err)
	}
	terms, err := privterms.Parse(string(src))
	if err != nil {
		t.Fatal(err)
	}
	root := repoRoot(t)
	manifestPath := os.Getenv("AII_PRIVTERMS_MANIFEST")
	rep, err := scanCheckoutWorktree(root, manifestPath, privterms.DefaultHostMinFiles, privterms.DefaultPublicMinFiles, terms)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) > 0 && strings.TrimSpace(manifestPath) == "" {
		t.Log("AII_PRIVTERMS_MANIFEST is unset: ran conservative unbound scan (no docs/ exclusion and no host:private exceptions)")
	}
	for _, f := range rep.Findings {
		t.Error(f)
	}
}

// guard:tree
func TestThePrivateTermsGuardRefusesWhatItIsFor(t *testing.T) {
	// The terms are fictional, made for this test; no real one is written
	// into the tree to prove the tree refuses it.
	terms, err := privterms.Parse("# fictional\nword:Zorvath\n\nsub:/srv/never-real/\n")
	if err != nil {
		t.Fatal(err)
	}
	hostPrivateID := privterms.RepoID(privterms.ProfileHost, privterms.SidePrivate)
	hostPublicID := privterms.RepoID(privterms.ProfileHost, privterms.SidePublic)
	sdkPrivateID := privterms.RepoID("sdk", privterms.SidePrivate)
	file := []byte("package x\n\n// asked of Zorvath on Tuesday\nconst p = \"/srv/never-real/data\"\n" +
		"// Zorvaths, zorvath and XZorvath are other words\n")
	got := terms.Scan(hostPrivateID, "internal/x/x.go", file)
	want := []string{
		"internal/x/x.go:3 contains private term #1 (word)",
		"internal/x/x.go:4 contains private term #2 (sub)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, f := range got {
		if strings.Contains(f, "Zorvath") || strings.Contains(f, "never-real") {
			t.Fatalf("a finding echoes the term it refuses: %s", f)
		}
	}

	allowed, err := privterms.Parse("word:Zorvath\nsub:/srv/never-real/\nallow:internal/x/x.go:Zorvath\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := allowed.Scan(hostPrivateID, "internal/x/x.go", file); len(got) != 1 || got[0] != want[1] {
		t.Fatalf("the allow line did not admit exactly its term: %q", got)
	}
	if got := allowed.Scan(hostPrivateID, "internal/y/y.go", file); len(got) != 2 {
		t.Fatalf("an allow line for one path admitted another: %q", got)
	}
	if got := allowed.Scan(hostPublicID, "internal/x/x.go", file); len(got) != 2 {
		t.Fatalf("a host:private allow line admitted host:public: %q", got)
	}
	if got := allowed.Scan(sdkPrivateID, "internal/x/x.go", file); len(got) != 2 {
		t.Fatalf("a host:private allow line admitted sdk:private: %q", got)
	}

	// A line the guard cannot read is refused, and named by number alone.
	for _, bad := range []string{
		"name:Zorvath\n",
		"word:\n",
		"allow:internal/x/x.go\n",
		"allow-repo:sdk:internal/x/x.go:Zorvath\n",
		"allow-repo:sdk:bogus:internal/x/x.go:Zorvath\n",
		"allow-repo:sdk:private:internal/x/x.go\n",
		"# only a comment\n",
	} {
		if _, err := privterms.Parse(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		} else if strings.Contains(err.Error(), "Zorvath") {
			t.Errorf("the refusal echoes the term: %v", err)
		}
	}

	t.Run("worktree_guard_binds_private_host_and_refuses_exemptions_on_public_or_unbound", func(t *testing.T) {
		runCleanGit := func(dir string, args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
			var env []string
			for _, kv := range os.Environ() {
				k, _, _ := strings.Cut(kv, "=")
				switch k {
				case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
					"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
					"GIT_REPLACE_REF_BASE":
					continue
				}
				env = append(env, kv)
			}
			cmd.Env = env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		makeCheckout := func(label string) string {
			t.Helper()
			dir := t.TempDir()
			runCleanGit(dir, "init", "-b", "main")
			runCleanGit(dir, "config", "user.name", "Test")
			runCleanGit(dir, "config", "user.email", "test@example.invalid")
			runCleanGit(dir, "config", "commit.gpgsign", "false")
			for rel, content := range map[string]string{
				"internal/x/x.go": "package x\n// Zorvath in " + label + "\n",
				"docs/guide.md":   "Zorvath in docs of " + label + "\n",
			} {
				p := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			runCleanGit(dir, "add", ".")
			runCleanGit(dir, "commit", "-m", "init "+label)
			return dir
		}

		privHost := makeCheckout("priv-host")
		pubHost := makeCheckout("pub-host")
		linkedWT := filepath.Join(t.TempDir(), "priv-host-wt")
		runCleanGit(privHost, "worktree", "add", "--detach", linkedWT, "HEAD")

		manifestBytes, err := json.Marshal(map[string]map[string]string{
			"host": {"kind": "host", "repo": privHost, "public_repo": pubHost},
		})
		if err != nil {
			t.Fatal(err)
		}
		manifestFile := filepath.Join(t.TempDir(), "sources.json")
		if err := os.WriteFile(manifestFile, manifestBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		hostOnlyTerms, err := privterms.Parse("word:Zorvath\nallow:internal/x/x.go:Zorvath\n")
		if err != nil {
			t.Fatal(err)
		}
		wantBoth := []string{
			"docs/guide.md:1 contains private term #1 (word)",
			"internal/x/x.go:2 contains private term #1 (word)",
		}

		for name, dir := range map[string]string{"priv_host": privHost, "linked_wt": linkedWT} {
			rep, err := scanCheckoutWorktree(dir, manifestFile, 1, 1, hostOnlyTerms)
			if err != nil || len(rep.Findings) != 0 || rep.Profile != privterms.ProfileHost || rep.RepoID != "host:private" {
				t.Fatalf("%s expected host:private PASS, got rep=%+v err=%v", name, rep, err)
			}
		}

		pubRep, err := scanCheckoutWorktree(pubHost, manifestFile, 1, 1, hostOnlyTerms)
		if err != nil {
			t.Fatalf("pub_host scan err: %v", err)
		}
		if pubRep.Profile != privterms.ProfilePublic || pubRep.RepoID != "host:public" || !slices.Equal(pubRep.Findings, wantBoth) {
			t.Fatalf("pub_host received private exemptions: rep=%+v wantFindings=%q", pubRep, wantBoth)
		}

		unboundRep, err := scanCheckoutWorktree(privHost, "", 1, 1, hostOnlyTerms)
		if err != nil {
			t.Fatalf("unbound scan err: %v", err)
		}
		if unboundRep.Profile != privterms.ProfilePublic || unboundRep.RepoID != "unbound" || !slices.Equal(unboundRep.Findings, wantBoth) {
			t.Fatalf("unbound scan received private exemptions: rep=%+v wantFindings=%q", unboundRep, wantBoth)
		}
	})
}
