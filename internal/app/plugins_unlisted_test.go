package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
)

func TestAPluginsDirectoryThatCannotBeListedIsAnErrorNotAnAbsence(t *testing.T) {
	t.Chdir(t.TempDir())
	a := &App{}

	if d := a.discoverPlugins(); d.Err != nil || len(d.Found) != 0 {
		t.Fatalf("a home with no plugins directory: %+v", d)
	}
	if got := installedPluginIDs(pluginfacility.Snapshot{}); got == nil {
		t.Fatal("a home with no plugins directory was read as a listing that failed")
	}

	if err := os.WriteFile("plugins", []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := a.discoverPlugins(); d.Err == nil {
		t.Fatalf("A LISTING THAT FAILED WAS AN EMPTY DISCOVERY: every plugin is withdrawn on it: %+v", d)
	}
	if got := installedPluginIDs(pluginfacility.Snapshot{}); got != nil {
		t.Fatalf("a listing that failed answered an installed set (%v): runtime material is retired and references released on it", got)
	}
}

func TestAPluginsDirectoryThatAppearsWhileItIsBeingListedIsNotARefusal(t *testing.T) {
	old := pluginDirsStep
	t.Cleanup(func() { pluginDirsStep = old })

	const slot = "org.example.slot"
	slotPath := filepath.Join("plugins", slot)

	cases := []struct {
		name string
		call func(*App) error
	}{
		{"pluginDirs", func(*App) error {
			dirs, err := pluginDirs()
			if err != nil {
				return err
			}
			if !containsDir(dirs, slotPath) {
				return errors.New("the retried listing did not return the slot that was there: " + fmt.Sprint(dirs))
			}
			return nil
		}},
		{"pluginSlotDirs", func(*App) error {
			dirs, err := pluginSlotDirs()
			if err != nil {
				return err
			}
			if !containsDir(dirs, slotPath) {
				return errors.New("the retried slot listing did not return the slot that was there: " + fmt.Sprint(dirs))
			}
			return nil
		}},
		{"installedPluginIDs", func(*App) error {
			got := installedPluginIDs(pluginfacility.Snapshot{})
			if got == nil {
				return errors.New("a listing that failed answered the installed set")
			}
			if !got[slot] {
				return errors.New("the installed set did not retain the slot that was there: " + fmt.Sprint(got))
			}
			return nil
		}},
		{"discoverPlugins", func(a *App) error {

			return a.discoverPlugins().Err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			appeared := false
			pluginDirsStep = func(step string) {
				if step != "notListed" || appeared {
					return
				}
				appeared = true
				if err := os.MkdirAll(slotPath, 0o750); err != nil {
					t.Errorf("standing in for an install that creates plugins/: %v", err)
				}
			}
			if err := c.call(&App{}); err != nil {
				t.Fatalf("%s refused a listing whose directory appeared while it was being listed: %v", c.name, err)
			}

			if !appeared {
				t.Fatalf("%s never reached the window: this control proved nothing", c.name)
			}
		})
	}
}

func TestAPathThatAppearsAgainAfterTheRetryIsRefused(t *testing.T) {
	old := pluginDirsStep
	t.Cleanup(func() { pluginDirsStep = old })

	t.Chdir(t.TempDir())
	var created, removed, replaced bool
	pluginDirsStep = func(step string) {
		switch step {
		case "notListed":
			created = true

			if err := os.Mkdir("plugins", 0o750); err != nil {
				t.Errorf("standing in for an install that creates plugins/: %v", err)
			}
		case "beforeRetry":
			removed = true

			if err := os.Remove("plugins"); err != nil {
				t.Errorf("taking the directory away before the retry: %v", err)
			}
		case "retryNotListed":
			replaced = true

			if err := os.WriteFile("plugins", []byte("not a directory"), 0o600); err != nil {
				t.Errorf("standing in for a path that is not a directory: %v", err)
			}
		}
	}

	dirs, err := pluginDirs()
	if err == nil {
		t.Fatalf("A PATH PRESENT AND UNLISTABLE ANSWERED AN EMPTY LISTING (%v): every plugin is withdrawn on it and their runtime material retired", dirs)
	}
	if !created || !removed || !replaced {
		t.Fatalf("the control never reached the window (created=%v removed=%v replaced=%v): it proved nothing", created, removed, replaced)
	}

	pluginDirsStep = old
	if got := installedPluginIDs(pluginfacility.Snapshot{}); got != nil {
		t.Fatalf("a listing that failed answered an installed set (%v): runtime material is retired and references released on it", got)
	}
}

func containsDir(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}
