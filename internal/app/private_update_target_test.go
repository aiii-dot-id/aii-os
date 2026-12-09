package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/updates"
)

const privateUpdateImage = "AII_TEST_PRIVATE_UPDATE_IMAGE"

func ranWithPrivateUpdateTarget(t *testing.T) bool {
	t.Helper()
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if image := os.Getenv(privateUpdateImage); image != "" {
		actual, err := filepath.EvalSymlinks(current)
		if err != nil {
			t.Fatal(err)
		}
		want, err := filepath.EvalSymlinks(image)
		if err != nil || actual != want {
			t.Fatalf("private test executable mismatch: %s, %s: %v", actual, want, err)
		}
		return false
	}
	source, err := os.Open(current)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	image := filepath.Join(t.TempDir(), filepath.Base(current))
	dest, err := os.OpenFile(image, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dest, source)
	closeErr := dest.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("copy private executable: %v, %v", copyErr, closeErr)
	}
	name := t.Name()
	cmd := exec.CommandContext(t.Context(), image, "-test.run=^"+regexp.QuoteMeta(name)+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), privateUpdateImage+"="+image)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: "+name+" (") || strings.Contains(string(out), "--- SKIP:") {
		t.Fatalf("private %s: %v\n%s", name, err, out)
	}

	t.Logf("private %s:\n%s", name, out)
	return true
}

func armedUpdate(t *testing.T, dir string) {
	t.Helper()
	image := os.Getenv(privateUpdateImage)
	if image == "" {
		t.Fatal("armed update needs a private executable")
	}
	owner, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	newSum := sha256.Sum256(contents)
	backup := []byte("the previous binary")
	sum := sha256.Sum256(backup)
	if newSum == sum {
		t.Fatal("private test executable unexpectedly matches placeholder backup")
	}
	record, err := json.Marshal(map[string]any{"owner": owner, "attempts": 0, "backup_sha256": hex.EncodeToString(sum[:]), "new_sha256": hex.EncodeToString(newSum[:])})
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(filepath.Dir(image), "."+filepath.Base(image))
	for suffix, data := range map[string][]byte{".previous": backup, ".update.json": record} {
		path := prefix + suffix
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Error(err)
			}
		})
	}
}

func TestRefusedConfigRestoresOnlyAnOwnedUpdateBesideAnOldLayout(t *testing.T) {
	if ranWithPrivateUpdateTarget(t) {
		return
	}
	image := os.Getenv(privateUpdateImage)

	for _, modern := range []bool{false, true} {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "config.json")
		raw, err := json.Marshal(map[string]any{"identity": map[string]string{"ledger_path": filepath.Join(dir, "ledger.jsonl")}, "no_such_key": true})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(cfg, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(cfg); err == nil {
			t.Fatal("fixture configuration was accepted")
		}
		if err = os.WriteFile(filepath.Join(dir, "aii.previous"), []byte("archived bytes"), 0600); err != nil {
			t.Fatal(err)
		}
		if modern {
			if err = os.Mkdir(filepath.Join(dir, ".update_pending"), 0700); err != nil {
				t.Fatal(err)
			}
			armedUpdate(t, dir)
			contents, err := os.ReadFile(image)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(contents)
			rec := filepath.Join(filepath.Dir(image), "."+filepath.Base(image)+".update.json")
			old, err := os.ReadFile(rec)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err = json.Unmarshal(old, &fields); err != nil {
				t.Fatal(err)
			}
			fields["attempts"] = 1
			fields["new_sha256"] = hex.EncodeToString(sum[:])
			raw, err = json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(rec, raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		var handovers int
		for i := 1; i <= 2; i++ {
			rolled, said, err := refusedConfigRollback(cfg, (&App{}).claimIdentity, updates.RequireSettledBootUpdate, updates.RollbackArmed, updates.RollBackUnsettled, func() error { return nil }, func() error { handovers++; return nil })
			if err != nil {
				t.Fatal(err)
			}
			wantSaid := ""
			if modern && i == 1 {
				wantSaid = refusedStartArmed
			}
			if rolled != (modern && i == 2) || said != wantSaid {
				t.Errorf("modern=%v start=%d: restored=%v, said %q; want restored=%v, said %q", modern, i, rolled, said, modern && i == 2, wantSaid)
			}
			_, err = os.Stat(cfg + configRefusedOnce)
			if modern && i == 1 {
				if err != nil {
					t.Errorf("first modern refusal was not recorded: %v", err)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("unexpected refused-start marker: %v", err)
			}
		}
		want := 0
		if modern {
			want = 1
		}
		if handovers != want {
			t.Errorf("modern=%v: %d handovers, want %d", modern, handovers, want)
		}
		if modern && readText(t, image) != "the previous binary" {
			t.Error("the owned predecessor was not restored")
		}

		got, err := os.ReadFile(filepath.Join(dir, "aii.previous"))
		if err != nil || string(got) != "archived bytes" {
			t.Errorf("modern=%v: legacy evidence changed: %q, %v", modern, got, err)
		}
	}
}
