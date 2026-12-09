package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func snapshotDirTree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		lines = append(lines, rel+":"+d.Type().String())
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func TestBareHomeStartRefusesEmptyAccountHomeWithoutWriting(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		setup func(t *testing.T, home string)
	}{
		{"bare_empty_home", nil, func(t *testing.T, home string) {}},
		{"explicit_empty_dir_flag", []string{"-dir="}, func(t *testing.T, home string) {}},
		{"explicit_empty_config_flag", []string{"-config="}, func(t *testing.T, home string) {}},
		{"explicit_empty_both_flags", []string{"-dir=", "-config="}, func(t *testing.T, home string) {}},
		{"home_with_unrelated_files_and_nonmatching_names", nil, func(t *testing.T, home string) {
			for _, d := range []string{
				"config",
				"data",
				filepath.Join("data", "backups"),
				filepath.Join("data", "set-aside", "notes"),
			} {
				if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, rel := range []string{
				"notes.txt",
				filepath.Join("data", "ledger-000001-000005.jsonl"),
				filepath.Join("data", "backups", "notes.txt"),
			} {
				if err := os.WriteFile(filepath.Join(home, rel), []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			tc.setup(t, home)
			before := snapshotDirTree(t, home)

			restore := tools.AccountHomeDirForTest(func() (string, error) { return home, nil })
			defer restore()
			t.Chdir(home)

			var stdout, stderr bytes.Buffer
			booted := false
			code := runCLI(tc.args, &stdout, &stderr, func(*app.Config) { booted = true })
			if code != 2 {
				t.Fatalf("expected exit 2, got %d (stderr=%q)", code, stderr.String())
			}
			if booted {
				t.Fatalf("boot callback must NOT be invoked on refused bare home start")
			}
			msg := stderr.String()
			for _, want := range []string{
				"refusing to start an identity in your account home directory",
				home,
				"aii init",
				"aii -dir FOLDER",
			} {
				if !strings.Contains(msg, want) {
					t.Fatalf("refusal message missing %q:\n%s", want, msg)
				}
			}
			after := snapshotDirTree(t, home)
			if before != after {
				t.Fatalf("refusal must write nothing:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

func TestBareHomeStartAllowsExplicitFlagsNonHomeAndExistingEvidence(t *testing.T) {
	t.Run("explicit -dir naming account home is allowed", func(t *testing.T) {
		home := t.TempDir()
		other := t.TempDir()
		restore := tools.AccountHomeDirForTest(func() (string, error) { return home, nil })
		defer restore()
		t.Chdir(other)

		var stdout, stderr bytes.Buffer
		booted := false
		code := runCLI([]string{"-dir", home}, &stdout, &stderr, func(*app.Config) { booted = true })
		if code != 0 || !booted {
			t.Fatalf("-dir home must proceed to boot: code=%d booted=%v stderr=%q", code, booted, stderr.String())
		}
	})

	t.Run("explicit -dir . inside account home is allowed", func(t *testing.T) {
		home := t.TempDir()
		restore := tools.AccountHomeDirForTest(func() (string, error) { return home, nil })
		defer restore()
		t.Chdir(home)

		var stdout, stderr bytes.Buffer
		booted := false
		code := runCLI([]string{"-dir", "."}, &stdout, &stderr, func(*app.Config) { booted = true })
		if code != 0 || !booted {
			t.Fatalf("-dir . must proceed to boot: code=%d booted=%v stderr=%q", code, booted, stderr.String())
		}
	})

	t.Run("explicit -config inside account home is allowed", func(t *testing.T) {
		home := t.TempDir()
		restore := tools.AccountHomeDirForTest(func() (string, error) { return home, nil })
		defer restore()
		t.Chdir(home)

		var stdout, stderr bytes.Buffer
		booted := false
		code := runCLI([]string{"-config", filepath.Join(home, "custom.json")}, &stdout, &stderr, func(*app.Config) { booted = true })
		if code != 0 || !booted {
			t.Fatalf("-config must proceed to boot: code=%d booted=%v stderr=%q", code, booted, stderr.String())
		}
	})

	t.Run("bare start in non-home dir, home subdirectory, and failed home lookup are allowed", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "alice")
		sub := filepath.Join(home, "slot0")
		nonHome := filepath.Join(base, "work")
		for _, d := range []string{home, sub, nonHome} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		for _, tc := range []struct {
			name   string
			cwd    string
			lookup func() (string, error)
		}{
			{"non_home", nonHome, func() (string, error) { return home, nil }},
			{"home_subdir", sub, func() (string, error) { return home, nil }},
			{"lookup_failed", home, func() (string, error) { return "", errors.New("no passwd") }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				restore := tools.AccountHomeDirForTest(tc.lookup)
				defer restore()
				t.Chdir(tc.cwd)

				var stdout, stderr bytes.Buffer
				booted := false
				code := runCLI(nil, &stdout, &stderr, func(*app.Config) { booted = true })
				if code != 0 || !booted {
					t.Fatalf("%s must proceed to boot: code=%d booted=%v stderr=%q", tc.name, code, booted, stderr.String())
				}
			})
		}
	})

	evidenceCases := []struct {
		name  string
		setup func(t *testing.T, home string)
	}{
		{"current_config", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "config", "config.json"), `{}`)
		}},
		{"legacy_config", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "config.json"), `{}`)
		}},
		{"sealed_segment_only", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "data", "segment-1-5.jsonl.gz"), "gz")
		}},
		{"backup_only", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "data", "backups", "ledger-20261122T060000Z-seq1.tar.age"), "age")
		}},
		{"set_aside_only", func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, "data", "set-aside", "id-20261122T060000Z-before-restore-to-seq1"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"restore_journal_only", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "data", "restore-journal.json"), `{}`)
		}},
		{"rollback_config_only", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "config", "config.json.before-0.2.4"), `{}`)
		}},
		{"db_only", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "data", "aii.db"), "sqlite")
		}},
		{"key_only", func(t *testing.T, home string) {
			writeHomeFile(t, filepath.Join(home, "data", "identity.sec"), "key")
		}},
	}
	for _, tc := range evidenceCases {
		t.Run("evidence:"+tc.name, func(t *testing.T) {
			home := t.TempDir()
			tc.setup(t, home)
			restore := tools.AccountHomeDirForTest(func() (string, error) { return home, nil })
			defer restore()
			t.Chdir(home)

			var stdout, stderr bytes.Buffer
			booted := false
			code := runCLI(nil, &stdout, &stderr, func(*app.Config) { booted = true })
			if code != 0 || !booted {
				t.Fatalf("evidence %s must NOT be refused: code=%d booted=%v stderr=%q", tc.name, code, booted, stderr.String())
			}
		})
	}

	if runtime.GOOS != "windows" {
		t.Run("evidence:dangling_config_symlink_not_refused_as_empty_home", func(t *testing.T) {
			home := t.TempDir()
			if err := os.MkdirAll(filepath.Join(home, "config"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(home, "missing.json"), filepath.Join(home, "config", "config.json")); err != nil {
				t.Fatal(err)
			}
			restore := tools.AccountHomeDirForTest(func() (string, error) { return home, nil })
			defer restore()
			t.Chdir(home)

			var stdout, stderr bytes.Buffer
			booted := false
			code := runCLI(nil, &stdout, &stderr, func(*app.Config) { booted = true })
			if strings.Contains(stderr.String(), "refusing to start an identity in your account home directory") {
				t.Fatalf("dangling config symlink must NOT trigger empty-home refusal (code=%d booted=%v stderr=%q)", code, booted, stderr.String())
			}
		})
	}
}

func TestRunCLIFlagSetHelpAndErrorControls(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	for _, helpFlag := range []string{"-h", "-help"} {
		t.Run("help:"+helpFlag, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			booted := false
			code := runCLI([]string{helpFlag}, &stdout, &stderr, func(*app.Config) { booted = true })
			if code != 0 || booted {
				t.Fatalf("%s must exit 0 without booting: code=%d booted=%v", helpFlag, code, booted)
			}
			if !strings.Contains(stderr.String(), "-dir") || !strings.Contains(stderr.String(), "-config") {
				t.Fatalf("%s must print flag usage to stderr, got %q", helpFlag, stderr.String())
			}
		})
	}

	t.Run("unknown_flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		booted := false
		code := runCLI([]string{"-no-such-flag"}, &stdout, &stderr, func(*app.Config) { booted = true })
		if code != 2 || booted {
			t.Fatalf("unknown flag must exit 2 without booting: code=%d booted=%v", code, booted)
		}
		if !strings.Contains(stderr.String(), "no-such-flag") {
			t.Fatalf("unknown flag must report error on stderr, got %q", stderr.String())
		}
	})

	t.Run("version_flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		booted := false
		code := runCLI([]string{"-version"}, &stdout, &stderr, func(*app.Config) { booted = true })
		if code != 0 || booted {
			t.Fatalf("-version must exit 0 without booting: code=%d booted=%v", code, booted)
		}
		if !strings.HasPrefix(strings.TrimSpace(stdout.String()), "AII OS v") {
			t.Fatalf("-version stdout mismatch: %q", stdout.String())
		}
	})

	t.Run("unrecognized_positional", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		booted := false
		code := runCLI([]string{"bogus-token"}, &stdout, &stderr, func(*app.Config) { booted = true })
		if code != 2 || booted {
			t.Fatalf("unrecognized positional must exit 2 without booting: code=%d booted=%v", code, booted)
		}
		if !strings.Contains(stderr.String(), "unrecognized argument") {
			t.Fatalf("expected unrecognized argument message, got %q", stderr.String())
		}
	})
}

func writeHomeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
