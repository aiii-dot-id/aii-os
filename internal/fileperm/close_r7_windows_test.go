//go:build windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestANameLedElsewhereIsSaidWhateverIsFoundInsideTheHeldFolder(t *testing.T) {
	name, first, second := throughAJunction(t)
	outside := t.TempDir()
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(h *heldDir) error {
		leadTo(t, filepath.Dir(name), filepath.Dir(second))
		err := prev(h)
		junctionTo(t, filepath.Join(first, "late"), outside)
		return err
	}
	changed, err := CloseOwnerOnlyDir(name)
	var pe *os.PathError
	if !changed || !errors.Is(err, ErrRootMoved) || !errors.As(err, &pe) || pe.Path != name {
		t.Fatalf("changed=%v err=%v; want true and ErrRootMoved with %s", changed, err, name)
	}
	if !errors.Is(err, ErrLinkOrJunction) {
		t.Fatalf("WHAT CAME INSIDE THE HELD FOLDER WAS NOT SAID BESIDE THE NAME: %v", err)
	}
	if ok, err := IsOwnerOnlyDir(first); err != nil || !ok {
		t.Fatalf("the folder that was read is not closed (%v, %v)", ok, err)
	}
}

func TestAPlainEntryThatCameIsNotSaidAsANameLedElsewhere(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, data)
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(h *heldDir) error {
		if err := os.WriteFile(filepath.Join(data, "late.txt"), []byte("late"), 0o600); err != nil {
			t.Fatal(err)
		}
		return prev(h)
	}
	if changed, err := CloseOwnerOnlyDir(data); !changed || err != nil {
		t.Fatalf("changed=%v err=%v; want true, nil", changed, err)
	}
}
