package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHasIdentityEvidenceInDirEmptyAndNegativeControls(t *testing.T) {
	t.Run("truly empty dir", func(t *testing.T) {
		dir := t.TempDir()
		hit, err := HasIdentityEvidenceInDir(dir)
		if err != nil || hit {
			t.Fatalf("empty dir: got (%v, %v), want (false, nil)", hit, err)
		}
	})

	t.Run("unrelated files, empty config and data dirs, and non-matching artifact names", func(t *testing.T) {
		dir := t.TempDir()
		for _, sub := range []string{
			"config",
			"data",
			filepath.Join("data", "backups"),
			filepath.Join("data", "set-aside", "notes"),
		} {
			if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, rel := range []string{
			"README.txt",
			filepath.Join("config", "other.json"),
			filepath.Join("config", "config.json.before-notaversion"),
			filepath.Join("data", "ledger-000001-000005.jsonl"),
			filepath.Join("data", "backups", "notes.txt"),
		} {
			if err := os.WriteFile(filepath.Join(dir, rel), []byte("unrelated"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		hit, err := HasIdentityEvidenceInDir(dir)
		if err != nil || hit {
			t.Fatalf("unrelated files must not count as identity evidence: got (%v, %v), want (false, nil)", hit, err)
		}
	})
}

func TestHasIdentityEvidenceInDirPositiveControls(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{"current config", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config", "config.json"), "{}")
		}},
		{"legacy config", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config.json"), "{}")
		}},
		{"non-dir config file (UnderAFile)", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config"), "not a dir")
		}},
		{"non-dir data file", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data"), "not a dir")
		}},
		{"rollback config before-version in config/", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config", "config.json.before-0.2.4"), "{}")
		}},
		{"rollback config before-version legacy", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config.json.before-0.2.4"), "{}")
		}},
		{"rollback config before-update", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config", "config.json.before-update"), "{}")
		}},
		{"rollback config rolled-back", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config.json.rolled-back"), "{}")
		}},
		{"rollback config refused-once", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config", "config.json.refused-once"), "")
		}},
		{"rollback sibling providers.json before-version", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "config", "providers.json.before-0.2.4"), "{}")
		}},
		{"rollback legacy providers.json before-version", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "providers.json.before-0.2.4"), "{}")
		}},
		{"ledger tail only", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "ledger.jsonl"), "{}\n")
		}},
		{"sealed segment only", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "segment-1-5.jsonl.gz"), "gz")
		}},
		{"backup snapshot only", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "backups", "ledger-20261122T060000Z-seq1.tar.age"), "age")
		}},
		{"backup working-set debris only", func(t *testing.T, dir string) {
			mustMkdir(t, filepath.Join(dir, "data", "backups", ".snapshot-work"))
		}},
		{"set-aside only", func(t *testing.T, dir string) {
			mustMkdir(t, filepath.Join(dir, "data", "set-aside", "id-20261122T060000Z-before-restore-to-seq1"))
		}},
		{"restore journal valid", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "restore-journal.json"), `{"phase":"staged"}`)
		}},
		{"restore journal corrupt", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "restore-journal.json"), `{corrupt`)
		}},
		{"restore new-machine marker", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "restore-new-machine.json"), `{}`)
		}},
		{"restore request", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "restore-request.json"), `{}`)
		}},
		{"restore new-machine dir", func(t *testing.T, dir string) {
			mustMkdir(t, filepath.Join(dir, "data", "restore-new-machine"))
		}},
		{"restore staging dir", func(t *testing.T, dir string) {
			mustMkdir(t, filepath.Join(dir, "data", ".restore-staging-1"))
		}},
		{"database only", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "aii.db"), "sqlite")
		}},
		{"key only", func(t *testing.T, dir string) {
			mustWriteFile(t, filepath.Join(dir, "data", "identity.sec"), "key")
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(t, dir)
			hit, err := HasIdentityEvidenceInDir(dir)
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}
			if !hit {
				t.Fatalf("%s must be detected as identity evidence", tc.name)
			}
		})
	}
}

func TestHasIdentityEvidenceInDirDanglingSymlinksAndPermissions(t *testing.T) {
	if runtime.GOOS != "windows" {
		danglingTargets := []string{
			"config",
			"data",
			filepath.Join("config", "config.json"),
			"config.json",
			filepath.Join("config", "config.json.before-0.2.4"),
			filepath.Join("data", "ledger.jsonl"),
			filepath.Join("data", "identity.sec"),
			filepath.Join("data", "aii.db"),
			filepath.Join("data", "restore-journal.json"),
			filepath.Join("data", "restore-new-machine.json"),
			filepath.Join("data", "backups"),
			filepath.Join("data", "set-aside"),
		}
		for _, rel := range danglingTargets {
			t.Run("dangling:"+rel, func(t *testing.T) {
				dir := t.TempDir()
				full := filepath.Join(dir, rel)
				mustMkdir(t, filepath.Dir(full))
				if err := os.Symlink(filepath.Join(dir, "does-not-exist"), full); err != nil {
					t.Fatal(err)
				}
				hit, err := HasIdentityEvidenceInDir(dir)
				if !hit && err == nil {
					t.Fatalf("dangling symlink %s must never read as empty home", rel)
				}
			})
		}

		if os.Geteuid() != 0 {
			for _, sub := range []string{"config", "data"} {
				t.Run("unreadable_dir:"+sub, func(t *testing.T) {
					dir := t.TempDir()
					p := filepath.Join(dir, sub)
					mustMkdir(t, p)
					if err := os.Chmod(p, 0o000); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Chmod(p, 0o700) })
					hit, err := HasIdentityEvidenceInDir(dir)
					if !hit && err == nil {
						t.Fatalf("unreadable %s/ must not read as empty home (got false, nil)", sub)
					}
				})
			}
		}
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWriteFile(t *testing.T, path, body string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
