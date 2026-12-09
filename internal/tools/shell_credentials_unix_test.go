//go:build (darwin && !ios) || (linux && !android)

package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestShellProtectsOperatorStoreLocationsEvenBeforeTheyExist(t *testing.T) {
	operator := t.TempDir()
	identity := t.TempDir()
	t.Setenv("HOME", identity)
	options := map[string]string{"XDG_CONFIG_HOME": filepath.Join(operator, "custom-config"), "CLOUDSDK_CONFIG": filepath.Join(operator, "cloud")}
	for _, platform := range []string{"darwin", "linux"} {
		paths, err := credentialStorePaths(platform, operator, func(k string) string { return options[k] })
		if err != nil {
			t.Fatal(err)
		}
		for _, need := range []string{".ssh", ".gnupg", ".aws", ".git-credentials", ".netrc", ".config/git/credentials", "custom-config/git/credentials", "cloud"} {
			if !slices.Contains(paths, filepath.Join(operator, need)) {
				t.Errorf("%s: missing %s", platform, need)
			}
		}
		for _, p := range paths {
			if strings.HasPrefix(p, identity+"/") {
				t.Errorf("%s: the child's home chose an operator store", platform)
			}
		}
	}
	options["GNUPGHOME"] = "relative"
	if _, err := credentialStorePaths("linux", operator, func(k string) string { return options[k] }); err == nil {
		t.Fatal("relative configured store was silently omitted")
	}
	if _, err := credentialStorePaths("darwin", "", func(string) string { return "" }); err == nil {
		t.Fatal("an unresolved operator home was accepted")
	}
}

func TestOperatorStoreDenialsFollowContainingGrantsAndKeepAliasTargets(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "real")
	if err := os.Mkdir(actual, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(actual, alias); err != nil {
		t.Fatal(err)
	}
	prefix := "(allow file-read* file-write* (subpath \"/fixture\"))\n"
	got, err := withSeatbeltCredentialStores(prefix, []string{alias, filepath.Join(root, "future")})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{firewall.ResolveSlot(alias), firewall.ResolvePath(actual), firewall.ResolveSlot(filepath.Join(root, "future"))} {
		q, err := firewall.SBPLString(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.TrimPrefix(got, prefix), "(deny file-read* file-write* file-read-metadata (subpath "+q+"))") {
			t.Errorf("missing final denial for %s", p)
		}
	}
	if _, err := withSeatbeltCredentialStores(prefix, []string{"relative"}); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Fatalf("bad store error = %v, want location named", err)
	}
	loopA := filepath.Join(root, "loop-a")
	loopB := filepath.Join(root, "loop-b")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatal(err)
	}
	if _, err := withSeatbeltCredentialStores(prefix, []string{loopA}); err == nil || !strings.Contains(err.Error(), loopA) {
		t.Fatalf("looping store error = %v, want location %q named", err, loopA)
	}
	toRoot := filepath.Join(root, "to-root")
	if err := os.Symlink("/", toRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := withSeatbeltCredentialStores(prefix, []string{toRoot}); err == nil || !strings.Contains(err.Error(), toRoot) {
		t.Fatalf("root-target store error = %v, want location %q named", err, toRoot)
	}
	danglingTarget := filepath.Join(root, "unmounted", "aws")
	dangling := filepath.Join(root, "dangling-aws")
	if err := os.Symlink(danglingTarget, dangling); err != nil {
		t.Fatal(err)
	}
	gotDangling, err := withSeatbeltCredentialStores(prefix, []string{dangling})
	if err != nil {
		t.Fatalf("dangling store refused unexpectedly: %v", err)
	}
	wantTarget := firewall.ResolvePath(danglingTarget)
	qTarget, err := firewall.SBPLString(wantTarget)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.TrimPrefix(gotDangling, prefix), "(deny file-read* file-write* file-read-metadata (subpath "+qTarget+"))") {
		t.Fatalf("dangling store missing target denial for %s:\n%s", wantTarget, gotDangling)
	}
	futureNested := filepath.Join(root, "absent-parent", "future-store")
	if _, err := withSeatbeltCredentialStores(prefix, []string{futureNested}); err != nil {
		t.Fatalf("absent future store under directory refused unexpectedly: %v", err)
	}
	regularAncestor := filepath.Join(root, "ordinary-file")
	if err := os.WriteFile(regularAncestor, []byte("not-a-dir\n"), 0600); err != nil {
		t.Fatal(err)
	}
	underFile := filepath.Join(regularAncestor, "child-store")
	if _, err := withSeatbeltCredentialStores(prefix, []string{underFile}); err == nil || !strings.Contains(err.Error(), underFile) {
		t.Fatalf("store under non-directory ancestor error = %v, want location %q named", err, underFile)
	}
}
