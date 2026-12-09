package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestAFileWhereAPluginStorageFolderBelongsIsSaidNotTakenForAbsent(t *testing.T) {
	const readableID = "org.example.readable"
	answers := map[string]func(string) ([]os.DirEntry, error){
		"this_system": os.ReadDir,
		"windows_answer": func(name string) ([]os.DirEntry, error) {
			entries, err := os.ReadDir(name)
			if err != nil && errors.Is(err, syscall.ENOTDIR) {
				return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
			}
			return entries, err
		},
	}
	for label, answer := range answers {
		t.Run(label, func(t *testing.T) {
			prev := readPluginStorageRoot
			readPluginStorageRoot = answer
			t.Cleanup(func() { readPluginStorageRoot = prev })

			views := func(t *testing.T, models func(dir string) string) ([]dashboard.PluginStoredView, string) {
				t.Helper()
				dir := t.TempDir()
				dataBase := filepath.Join(dir, "plugins-data")
				leafDir := filepath.Join(dataBase, ".by-id", pluginhost.PluginStorageLeaf(readableID))
				if err := os.MkdirAll(leafDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(leafDir+".id", []byte(readableID+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(leafDir, "kept.txt"), []byte("readable-data"), 0o600); err != nil {
					t.Fatal(err)
				}
				a := New(&Config{
					SourcePath: filepath.Join(dir, "config.json"),
					Identity:   IdentityConfig{LedgerPath: filepath.Join(dir, "ledger.jsonl")},
				})
				a.pluginOpts = &pluginhost.Options{PluginDataDir: dataBase, AdoptModelsDir: models(dir)}
				return a.pluginStoredViews()
			}
			readablePreserved := func(t *testing.T, vs []dashboard.PluginStoredView) {
				t.Helper()
				for _, v := range vs {
					if v.ID == readableID && v.Files == 1 {
						return
					}
				}
				t.Fatalf("the readable plugin data was lost: %+v", vs)
			}

			t.Run("file_at_the_models_root_is_said", func(t *testing.T) {
				vs, storedErr := views(t, func(dir string) string {
					p := filepath.Join(dir, "plugins-models")
					if err := os.WriteFile(p, []byte("not-a-dir"), 0o600); err != nil {
						t.Fatal(err)
					}
					return p
				})
				if !strings.Contains(storedErr, "plugin models directory could not be listed") {
					t.Fatalf("a file at the models root was not said: StoredError %q", storedErr)
				}
				readablePreserved(t, vs)
			})

			t.Run("file_above_the_models_root_is_said", func(t *testing.T) {
				vs, storedErr := views(t, func(dir string) string {
					p := filepath.Join(dir, "models-parent")
					if err := os.WriteFile(p, []byte("not-a-dir"), 0o600); err != nil {
						t.Fatal(err)
					}
					return filepath.Join(p, "plugins-models")
				})
				if !strings.Contains(storedErr, "plugin models directory could not be listed") {
					t.Fatalf("a file above the models root was not said: StoredError %q", storedErr)
				}
				readablePreserved(t, vs)
			})

			t.Run("link_to_nothing_at_the_models_root_is_said", func(t *testing.T) {
				vs, storedErr := views(t, func(dir string) string {
					p := filepath.Join(dir, "plugins-models")
					if err := os.Symlink(filepath.Join(dir, "gone"), p); err != nil {
						t.Skipf("this account cannot make a link here: %v", err)
					}
					return p
				})
				if !strings.Contains(storedErr, "plugin models directory could not be listed") || !strings.Contains(storedErr, "a link to nothing") {
					t.Fatalf("a link to nothing at the models root was not said: StoredError %q", storedErr)
				}
				readablePreserved(t, vs)
			})

			t.Run("absent_models_root_stays_quiet", func(t *testing.T) {
				vs, storedErr := views(t, func(dir string) string { return filepath.Join(dir, "plugins-models-absent") })
				if storedErr != "" {
					t.Fatalf("an absent models root was said: StoredError %q", storedErr)
				}
				readablePreserved(t, vs)
			})
		})
	}
}

func TestAStorageFolderFoundAfterItsListingSaidAbsentKeepsTheError(t *testing.T) {
	const readableID = "org.example.readable"
	dir := t.TempDir()
	dataBase := filepath.Join(dir, "plugins-data")
	leafDir := filepath.Join(dataBase, ".by-id", pluginhost.PluginStorageLeaf(readableID))
	if err := os.MkdirAll(leafDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leafDir+".id", []byte(readableID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leafDir, "kept.txt"), []byte("readable-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	models := filepath.Join(dir, "plugins-models")
	if err := os.MkdirAll(models, 0o700); err != nil {
		t.Fatal(err)
	}
	prev := readPluginStorageRoot
	readPluginStorageRoot = func(name string) ([]os.DirEntry, error) {
		if name == models {
			return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { readPluginStorageRoot = prev })
	a := New(&Config{
		SourcePath: filepath.Join(dir, "config.json"),
		Identity:   IdentityConfig{LedgerPath: filepath.Join(dir, "ledger.jsonl")},
	})
	a.pluginOpts = &pluginhost.Options{PluginDataDir: dataBase, AdoptModelsDir: models}
	vs, storedErr := a.pluginStoredViews()
	if !strings.Contains(storedErr, "plugin models directory could not be listed") {
		t.Fatalf("a models folder that is there but was not read was counted as absent: StoredError %q", storedErr)
	}
	for _, v := range vs {
		if v.ID == readableID && v.Files == 1 {
			return
		}
	}
	t.Fatalf("the readable plugin data was lost: %+v", vs)
}
