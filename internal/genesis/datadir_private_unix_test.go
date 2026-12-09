//go:build unix

package genesis_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
)

func TestBirthDataDirPrivateUnder022UmaskSubprocess(t *testing.T) {
	if os.Getenv("AII_TEST_BIRTH_UMASK022_CHILD") == "1" {
		syscall.Umask(0o022)
		ancestor := filepath.Join(t.TempDir(), "open-ancestor")
		if err := os.Mkdir(ancestor, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(ancestor, 0o755); err != nil {
			t.Fatal(err)
		}
		dataDir := filepath.Join(ancestor, "mid", "data")
		root := genesistest.NewRoot(t)
		born, err := genesis.Birth(&genesis.BirthConfig{
			Ring0Bundle: root.Ring0Bundle(t),
			Root:        root.Env,
			KeyPath:     filepath.Join(dataDir, "identity.sec"),
			LedgerPath:  filepath.Join(dataDir, "ledger.jsonl"),
			DBPath:      filepath.Join(dataDir, "aii.db"),
		})
		if err != nil {
			t.Fatalf("Birth under 022 umask: %v", err)
		}
		defer born.Ledger.Close()

		afi, err := os.Stat(ancestor)
		if err != nil {
			t.Fatal(err)
		}
		if got := afi.Mode().Perm(); got != 0o755 {
			t.Fatalf("existing ancestor mode changed: got %#o, want 0755", got)
		}

		for _, created := range []string{filepath.Join(ancestor, "mid"), dataDir} {
			fi, err := os.Stat(created)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got != 0o700 {
				t.Fatalf("created dir %s mode = %#o under 022 umask, want 0700", created, got)
			}
			if ok, err := fileperm.IsOwnerOnlyDir(created); err != nil || !ok {
				t.Fatalf("IsOwnerOnlyDir(%s) = (%v, %v), want true", created, ok, err)
			}
		}
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestBirthDataDirPrivateUnder022UmaskSubprocess$", "-test.v")
	cmd.Env = append(os.Environ(), "AII_TEST_BIRTH_UMASK022_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("isolated 022-umask child failed: %v\n%s", err, out)
	}
}

func TestBirthPreservesExistingHomePermissions(t *testing.T) {
	existing := filepath.Join(t.TempDir(), "existing-home")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	root := genesistest.NewRoot(t)
	born, err := genesis.Birth(&genesis.BirthConfig{
		Ring0Bundle: root.Ring0Bundle(t),
		Root:        root.Env,
		KeyPath:     filepath.Join(existing, "identity.sec"),
		LedgerPath:  filepath.Join(existing, "ledger.jsonl"),
		DBPath:      filepath.Join(existing, "aii.db"),
	})
	if err != nil {
		t.Fatalf("Birth into existing home: %v", err)
	}
	defer born.Ledger.Close()

	fi, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o755 {
		t.Fatalf("existing home mode changed: got %#o, want 0755", got)
	}
}
