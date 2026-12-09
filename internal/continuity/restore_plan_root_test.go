package continuity

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAFileWhereTheSetAsideFolderBelongsIsNeverAFreeName(t *testing.T) {
	fixedNow := time.Date(2026, 12, 3, 15, 15, 10, 500_000_000, time.UTC)
	answers := map[string]func(string) (fs.FileInfo, error){
		"this_system": os.Lstat,
		"windows_answer": func(name string) (fs.FileInfo, error) {
			info, err := os.Lstat(name)
			if err != nil && errors.Is(err, syscall.ENOTDIR) {
				return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrNotExist}
			}
			return info, err
		},
	}
	for label, answer := range answers {
		t.Run(label, func(t *testing.T) {
			prev := lstatSetAsideName
			lstatSetAsideName = answer
			t.Cleanup(func() { lstatSetAsideName = prev })

			plant := func(t *testing.T) (Settings, string) {
				t.Helper()
				home := t.TempDir()
				cfg := Settings{Identity: Identity{
					LedgerPath: filepath.Join(home, "ledger.jsonl"),
					DBPath:     filepath.Join(home, "aii.db"),
					KeyPath:    filepath.Join(home, "identity.sec"),
				}}
				staged := filepath.Join(home, "staged")
				if err := os.MkdirAll(staged, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
					t.Fatal(err)
				}
				return cfg, staged
			}

			t.Run("file_root_refused_before_a_journal", func(t *testing.T) {
				cfg, staged := plant(t)
				if err := os.WriteFile(setAsideRoot(cfg), []byte("not-a-dir"), 0o600); err != nil {
					t.Fatal(err)
				}
				j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSnapshot, Name: "snap"}, staged, staged, 2, "fp", "Restorable", fixedNow)
				if err == nil {
					t.Fatalf("a plan was made over a file at the set-aside root: aside %q", j.Aside)
				}
				if !strings.Contains(err.Error(), "is not a folder") {
					t.Fatalf("the refusal does not say the root is not a folder: %v", err)
				}
			})

			t.Run("absent_root_takes_the_first_name", func(t *testing.T) {
				cfg, staged := plant(t)
				j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSnapshot, Name: "snap"}, staged, staged, 2, "fp", "Restorable", fixedNow)
				if err != nil {
					t.Fatalf("an absent set-aside root was refused: %v", err)
				}
				if filepath.Dir(j.Aside) != setAsideRoot(cfg) {
					t.Fatalf("aside %q is not under %q", j.Aside, setAsideRoot(cfg))
				}
			})

			t.Run("link_to_nothing_at_the_root_refused_before_a_journal", func(t *testing.T) {
				cfg, staged := plant(t)
				if err := os.Symlink(filepath.Join(filepath.Dir(setAsideRoot(cfg)), "gone"), setAsideRoot(cfg)); err != nil {
					t.Skipf("this account cannot make a link here: %v", err)
				}
				j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSnapshot, Name: "snap"}, staged, staged, 2, "fp", "Restorable", fixedNow)
				if err == nil {
					t.Fatalf("a plan was made over a link to nothing at the set-aside root: aside %q", j.Aside)
				}
				if !strings.Contains(err.Error(), "a link to nothing") {
					t.Fatalf("the refusal does not say the link goes nowhere: %v", err)
				}
			})

			t.Run("link_to_a_folder_at_the_root_takes_a_name", func(t *testing.T) {
				cfg, staged := plant(t)
				target := filepath.Join(filepath.Dir(setAsideRoot(cfg)), "real-set-aside")
				if err := os.MkdirAll(target, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, setAsideRoot(cfg)); err != nil {
					t.Skipf("this account cannot make a link here: %v", err)
				}
				if _, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSnapshot, Name: "snap"}, staged, staged, 2, "fp", "Restorable", fixedNow); err != nil {
					t.Fatalf("a link to a folder at the set-aside root was refused: %v", err)
				}
			})

			t.Run("folder_root_with_a_collision_takes_the_next_name", func(t *testing.T) {
				cfg, staged := plant(t)
				first, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSnapshot, Name: "snap"}, staged, staged, 2, "fp", "Restorable", fixedNow)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(first.Aside, 0o700); err != nil {
					t.Fatal(err)
				}
				next, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSnapshot, Name: "snap"}, staged, staged, 2, "fp", "Restorable", fixedNow)
				if err != nil {
					t.Fatalf("a folder root with one set in it was refused: %v", err)
				}
				if next.Aside == first.Aside {
					t.Fatalf("the taken name %q was given again", first.Aside)
				}
			})
		})
	}
}
