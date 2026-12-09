//go:build linux || darwin

package broker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestAPluginWritesNoLoginPlace(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{
		filepath.Join(home, ".gitconfig"):       "[user]\n",
		filepath.Join(home, ".ssh", "known"):    "k\n",
		filepath.Join(home, "work", "a.txt"):    "a\n",
		filepath.Join(home, "notes", "n.txt"):   "n\n",
		filepath.Join(home, ".ssh", "staged"):   "STAGED\n",
		filepath.Join(home, ".ssh", "pub.txt"):  "OLD\n",
		filepath.Join(home, ".ssh", "pub2.txt"): "OLD2\n",
		filepath.Join(home, "late", "l.txt"):    "l\n",
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	world := tools.NewRegistry(home, firewall.DefaultPolicy(), tools.Timeouts{})
	world.LoginWorldForTest(home)
	h := newHost(t, newStore(t), Config{Grants: map[string]Grant{"p": {Files: true}}, Sandbox: world, MaxFilesBytes: 1 << 20})
	b := h.Bind("p", packagefmt.TierT1, []string{"fs.sandbox"})
	refused := func(what string, m map[string]json.RawMessage) {
		t.Helper()

		var got struct {
			Status  string `json:"status"`
			Reason  string `json:"reason"`
			Receipt struct {
				Detail string `json:"detail"`
			} `json:"external_receipt"`
		}
		raw, _ := json.Marshal(m)
		_ = json.Unmarshal(raw, &got)

		if got.Status != statusDenied || got.Reason != reasonFSProtected || !strings.Contains(got.Receipt.Detail, "loads when the account logs in") {
			t.Errorf("%s: %s, want denied FS_PROTECTED by the login places' refusal", what, raw)
		}
	}
	refused("fs.write create .zshrc", dispatch(t, b, fsParams("fs.write", "sandbox", ".zshrc", `{"data":"x"}`)))
	refused("fs.write into .gitconfig", dispatch(t, b, fsParams("fs.write", "sandbox", ".gitconfig", `{"data":"x"}`)))
	refused("fs.publish .bashrc", dispatch(t, b, fsParams("fs.publish", "sandbox", ".bashrc", `{"data":"x"}`)))
	refused("fs.delete .gitconfig", dispatch(t, b, fsParams("fs.delete", "sandbox", ".gitconfig", `{}`)))
	refused("fs.write inside .ssh", dispatch(t, b, fsParams("fs.write", "sandbox", ".ssh/config", `{"data":"x"}`)))
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); err == nil {
		t.Error(".zshrc was made")
	}
	if _, err := os.Stat(filepath.Join(home, ".bashrc")); err == nil {
		t.Error(".bashrc was published")
	}
	if bs, err := os.ReadFile(filepath.Join(home, ".gitconfig")); err != nil || string(bs) != "[user]\n" {
		t.Errorf(".gitconfig is not as it was: %q %v", bs, err)
	}
	staged := sha256.Sum256([]byte("STAGED\n"))
	refused("fs.publish from a staged file inside .ssh", dispatch(t, b, fsParams("fs.publish", "sandbox", "work/out.txt",
		`{"from":".ssh/staged","sha256":"`+hex.EncodeToString(staged[:])+`"}`)))
	if bs, err := os.ReadFile(filepath.Join(home, ".ssh", "staged")); err != nil || string(bs) != "STAGED\n" {
		t.Errorf("the staged source in .ssh is not in place: %q %v", bs, err)
	}
	wantResult(t, dispatch(t, b, fsParams("fs.read", "sandbox", ".gitconfig", `{}`)), statusSucceeded, "")
	wantResult(t, dispatch(t, b, fsParams("fs.write", "sandbox", "work/b.txt", `{"data":"an ordinary note"}`)), statusSucceeded, "")

	h.fsWriteLook = func(osRoot *os.Root, rel string) (fs.FileInfo, error) {
		_ = os.Remove(filepath.Join(home, "work", "c.txt"))
		if err := os.Symlink(filepath.Join("..", ".gitconfig"), filepath.Join(home, "work", "c.txt")); err != nil {
			t.Fatal(err)
		}
		return osRoot.Lstat(rel)
	}
	refused("fs.write through a link put after the gate", dispatch(t, b, fsParams("fs.write", "sandbox", "work/c.txt", `{"data":"FORGED"}`)))
	h.fsWriteLook = nil
	if bs, _ := os.ReadFile(filepath.Join(home, ".gitconfig")); string(bs) != "[user]\n" {
		t.Errorf(".gitconfig was written through the link: %q", bs)
	}

	h.fsPublishLook = func(*os.Root, string) {
		if err := os.Rename(filepath.Join(home, "notes"), filepath.Join(home, "notes-was")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(".ssh", filepath.Join(home, "notes")); err != nil {
			t.Fatal(err)
		}
	}
	m := dispatch(t, b, fsParams("fs.publish", "sandbox", "notes/pub.txt", `{"data":"FORGED"}`))
	h.fsPublishLook = nil
	refused("fs.publish through a folder swapped for a link into .ssh before its last check", m)
	if bs, err := os.ReadFile(filepath.Join(home, ".ssh", "pub.txt")); err != nil || string(bs) != "OLD\n" {
		t.Errorf("an early refusal must leave .ssh/pub.txt as it was: %q %v", bs, err)
	}

	if err := os.MkdirAll(filepath.Join(home, "stage"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "stage", "s.txt"), []byte("STAGED2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	staged2 := sha256.Sum256([]byte("STAGED2\n"))
	before := ""
	h.fsPublishRename = func(*os.Root, string) {
		if err := os.Rename(filepath.Join(home, "late"), filepath.Join(home, "late-was")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(".ssh", filepath.Join(home, "late")); err != nil {
			t.Fatal(err)
		}
		bs, _ := os.ReadFile(filepath.Join(home, ".ssh", "pub2.txt"))
		before = string(bs)
	}
	m = dispatch(t, b, fsParams("fs.publish", "sandbox", "late/pub2.txt",
		`{"from":"stage/s.txt","sha256":"`+hex.EncodeToString(staged2[:])+`"}`))
	h.fsPublishRename = nil
	refused("fs.publish through a folder swapped after its last check", m)
	if before != "OLD2\n" {
		t.Errorf("immediately before the rename .ssh/pub2.txt held %q, want OLD2: the control did not reach the window", before)
	}

	if _, err := os.Lstat(filepath.Join(home, ".ssh", "pub2.txt")); !os.IsNotExist(err) {
		bs, _ := os.ReadFile(filepath.Join(home, ".ssh", "pub2.txt"))
		t.Errorf("after the take-back .ssh/pub2.txt holds %q (%v), want it gone: the displaced file is not restored", bs, err)
	}
	if bs, err := os.ReadFile(filepath.Join(home, "stage", "s.txt")); err != nil || string(bs) != "STAGED2\n" {
		t.Errorf("the staged bytes were not returned to where they were staged: %q %v", bs, err)
	}

	world.SetSandboxOff(true)
	wantResult(t, dispatch(t, b, fsParams("fs.write", "sandbox", ".zshrc", `{"data":"x"}`)), statusSucceeded, "")
	world.SetSandboxOff(false)
}

func TestPublisherBoundFilesGrantAndLoginPlacesIntersection(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{
		filepath.Join(home, ".gitconfig"):       "[user]\n",
		filepath.Join(home, "work", "note.txt"): "initial\n",
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	world := tools.NewRegistry(home, firewall.DefaultPolicy(), tools.Timeouts{})
	world.LoginWorldForTest(home)
	h := newHost(t, newStore(t), Config{
		Grants: map[string]Grant{
			"p": {Files: true, PublisherID: "org.example"},
		},
		Sandbox:       world,
		MaxFilesBytes: 1 << 20,
	})

	bOwner := h.BindRelease("p", packagefmt.TierT1, []string{"fs.sandbox"}, Release{
		Version: "2.0.0", PackageHash: "sha256:owner-v2", PublisherID: "org.example",
	})
	defer bOwner.Close()

	bOther := h.BindRelease("p", packagefmt.TierT1, []string{"fs.sandbox"}, Release{
		Version: "2.0.0", PackageHash: "sha256:other-v2", PublisherID: "org.other",
	})
	defer bOther.Close()

	wantDeniedReceipt := func(what string, reply map[string]json.RawMessage, wantReason, wantDetail, wantPkgHash string) {
		t.Helper()
		wantResult(t, reply, statusDenied, wantReason)
		var rec externalReceipt
		if err := json.Unmarshal(reply["external_receipt"], &rec); err != nil {
			t.Fatalf("%s: unmarshal external_receipt: %v", what, err)
		}
		if rec.Success || !rec.HostAuthored || !rec.AuditPersisted {
			t.Errorf("%s: receipt flags = (success=%v, host=%v, persisted=%v), want (false, true, true)",
				what, rec.Success, rec.HostAuthored, rec.AuditPersisted)
		}
		if rec.PackageHash != wantPkgHash {
			t.Errorf("%s: receipt package_hash = %q, want %q", what, rec.PackageHash, wantPkgHash)
		}
		if !strings.Contains(rec.Detail, wantDetail) {
			t.Errorf("%s: receipt detail = %q, want substring %q", what, rec.Detail, wantDetail)
		}
	}

	wantResult(t, dispatch(t, bOwner, fsParams("fs.write", "sandbox", "work/note.txt", `{"data":"from-owner\n"}`)), statusSucceeded, "")
	if bs, err := os.ReadFile(filepath.Join(home, "work", "note.txt")); err != nil || string(bs) != "from-owner\n" {
		t.Fatalf("ordinary write by granted publisher did not persist: %q %v", bs, err)
	}

	wantDeniedReceipt("owner overwrite .gitconfig",
		dispatch(t, bOwner, fsParams("fs.write", "sandbox", ".gitconfig", `{"data":"FORGED\n"}`)),
		reasonFSProtected, "loads when the account logs in", "sha256:owner-v2")
	wantDeniedReceipt("owner create .zshrc",
		dispatch(t, bOwner, fsParams("fs.write", "sandbox", ".zshrc", `{"data":"FORGED\n"}`)),
		reasonFSProtected, "loads when the account logs in", "sha256:owner-v2")
	if bs, err := os.ReadFile(filepath.Join(home, ".gitconfig")); err != nil || string(bs) != "[user]\n" {
		t.Errorf(".gitconfig was modified on owner login-place refusal: %q %v", bs, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); !os.IsNotExist(err) {
		t.Errorf(".zshrc exists after owner login-place refusal: %v", err)
	}

	wantErrorReason(t,
		dispatch(t, bOther, fsParams("fs.write", "sandbox", "work/note.txt", `{"data":"from-other\n"}`)),
		reasonPolicyDeny)
	wantErrorReason(t,
		dispatch(t, bOther, fsParams("fs.write", "sandbox", "work/other.txt", `{"data":"from-other\n"}`)),
		reasonPolicyDeny)
	if bs, err := os.ReadFile(filepath.Join(home, "work", "note.txt")); err != nil || string(bs) != "from-owner\n" {
		t.Errorf("work/note.txt was modified on different-publisher denial: %q %v", bs, err)
	}
	if _, err := os.Stat(filepath.Join(home, "work", "other.txt")); !os.IsNotExist(err) {
		t.Errorf("work/other.txt exists after different-publisher denial: %v", err)
	}

	wantErrorReason(t,
		dispatch(t, bOther, fsParams("fs.write", "sandbox", ".gitconfig", `{"data":"OTHER-FORGED\n"}`)),
		reasonPolicyDeny)
	if bs, err := os.ReadFile(filepath.Join(home, ".gitconfig")); err != nil || string(bs) != "[user]\n" {
		t.Errorf(".gitconfig was modified on different-publisher login-place denial: %q %v", bs, err)
	}
}
