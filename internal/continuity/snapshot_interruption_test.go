package continuity

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
)

type interruptSnapshotProof struct {
	context.Context
	root, nested string
}

func (c interruptSnapshotProof) Done() <-chan struct{} {
	paths, _ := filepath.Glob(filepath.Join(c.root, privateWorkPrefix+"*.tmp", c.nested, SnapshotDB))
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		var head [16]byte
		n, err := f.Read(head[:])
		f.Close()
		if err == nil && n == len(head) && string(head[:]) == "SQLite format 3\x00" {
			os.Exit(71)
		}
	}
	return c.Context.Done()
}
func TestInterruptedSnapshotProofLeavesClearBytesOnlyUnderTheLiveRoot(t *testing.T) {
	if mode := os.Getenv("AII_TEST_INTERRUPT_SNAPSHOT_STAGE"); mode != "" {
		a, _, _ := maintAppWithRecovery(t)
		cfg := a.configSnapshot()
		dir := a.backupsDir(cfg)
		if err := os.WriteFile(os.Getenv("AII_TEST_SNAPSHOT_ROOT_RECEIPT"), []byte(cfg.PrivateDataDir), 0600); err != nil {
			t.Fatal(err)
		}
		ctx := interruptSnapshotProof{Context: t.Context(), root: cfg.PrivateDataDir}
		if mode == "capture" {
			ctx.nested = ".restore-proof"
			_, err := a.continuity.takeSnapshot(ctx, cfg, dir, false)
			t.Fatalf("capture returned: %v", err)
		}
		made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
		if err != nil {
			t.Fatal(err)
		}
		k := keptAt(t, dir, made.Record, true)
		switch mode {
		case "verify":
			ctx.nested = "restore-proof"
			err = a.continuity.proveKept(ctx, cfg, dir, k)
		case "sign":
			asBeforeSigning(t, a, dir, k)
			ctx.nested = "proof"
			err = a.continuity.signOne(ctx, cfg, dir, k, a.door.kp, map[uint64]string{k.Record: a.ledger.LastHash()})
		default:
			t.Fatalf("unknown interruption stage %q", mode)
		}
		t.Fatalf("%s returned before the simulated interruption: %v", mode, err)
	}
	for _, mode := range []string{"capture", "verify", "sign"} {
		t.Run(mode, func(t *testing.T) {
			container, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			receipt := filepath.Join(container, "root")
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInterruptedSnapshotProofLeavesClearBytesOnlyUnderTheLiveRoot$", "-test.timeout=1m")

			cmd.Env = append(os.Environ(), "TMPDIR="+container, "TMP="+container, "TEMP="+container, "GOTMPDIR="+container, "AII_TEST_INTERRUPT_SNAPSHOT_STAGE="+mode, "AII_TEST_SNAPSHOT_ROOT_RECEIPT="+receipt)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 71 {
				t.Fatalf("interruption was not reached: %v\n%s", err, output)
			}
			b, err := os.ReadFile(receipt)
			if err != nil {
				t.Fatal(err)
			}
			root := string(b)
			rel, err := filepath.Rel(container, root)
			if err != nil || !filepath.IsLocal(rel) || rel == "." {
				t.Fatalf("outside fixture: %s", root)
			}
			scratch, err := PrivateSnapshotEvidence(root)
			if err != nil || scratch == "" {
				t.Fatalf("lost interruption evidence: %q %v", scratch, err)
			}
			nested := map[string]string{"capture": ".restore-proof", "verify": "restore-proof", "sign": "proof"}[mode]
			b, err = os.ReadFile(filepath.Join(scratch, nested, SnapshotDB))
			if err != nil || !bytes.HasPrefix(b, []byte("SQLite format 3\x00")) {
				t.Fatalf("private nested evidence: %v", err)
			}
			backups := filepath.Join(root, BackupsDirName)
			files, err := os.ReadDir(backups)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			if mode != "capture" {
				count = 1
			}
			if len(files) != count {
				t.Fatalf("backup destination at interruption: %v", files)
			}
			for _, entry := range files {
				b, err := os.ReadFile(filepath.Join(backups, entry.Name()))
				if err != nil || !strings.HasSuffix(entry.Name(), escrow.SnapshotSuffix) || !bytes.HasPrefix(b, []byte("age-encryption.org/v1\n")) {
					t.Fatalf("backup destination contains a non-age artifact %s: %v", entry.Name(), err)
				}
			}
			cfg := Settings{PrivateDataDir: root, Identity: Identity{LedgerPath: filepath.Join(root, "ledger.jsonl"), DBPath: filepath.Join(root, "aii.db")}}
			safe := true
			r := New(Wires{Safe: func() bool { return safe }, Active: func(id Identity) Identity { return id }})
			r.SweepSnapshotDebrisAtBoot(cfg)
			if _, err := os.Stat(scratch); err != nil {
				t.Fatalf("SAFE discarded possible recovery evidence: %v", err)
			}
			other := filepath.Join(root, privateWorkPrefix+"operator-notes.tmp")
			if err := os.Mkdir(other, 0700); err != nil {
				t.Fatal(err)
			}
			safe = false
			r.SweepSnapshotDebrisAtBoot(cfg)
			if _, err := os.Stat(scratch); !os.IsNotExist(err) {
				t.Fatalf("interrupted scratch remained: %v", err)
			}
			for _, path := range []string{other, cfg.Identity.LedgerPath, cfg.Identity.DBPath} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("cleanup affected %s: %v", path, err)
				}
			}
		})
	}
}
