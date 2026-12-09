//go:build windows

package install

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestMachineRegistrationDistinguishesValidFormsAndIncompleteQuote(t *testing.T) {
	setVal := func(t *testing.T, v string) {
		t.Helper()
		k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		if err := k.SetStringValue(MachineValue, v); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if ck, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE); err == nil {
				_ = ck.DeleteValue(MachineValue)
				ck.Close()
			}
		})
	}

	t.Run("genuine absence returns unregistered with nil error", func(t *testing.T) {
		if ck, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE); err == nil {
			_ = ck.DeleteValue(MachineValue)
			ck.Close()
		}
		p, ok, err := MachineRegistration()
		if err != nil || ok || p != "" {
			t.Fatalf("absent Run value: got (%q, %v, %v), want (\"\", false, nil)", p, ok, err)
		}
	})

	t.Run("generated launcher form resolves sibling aii.exe", func(t *testing.T) {
		dir := `C:\Users\j\AppData\Local\Programs\AII OS`
		setVal(t, `"`+filepath.Join(dir, "AII OS.exe")+`" --machine`)
		want := filepath.Join(dir, "aii.exe")
		p, ok, err := MachineRegistration()
		if err != nil || !ok || p != want {
			t.Fatalf("launcher form: got (%q, %v, %v), want (%q, true, nil)", p, ok, err, want)
		}
	})

	t.Run("directly named aii.exe reads back verbatim", func(t *testing.T) {
		want := `C:\Custom\aii.exe`
		setVal(t, `"`+want+`" machine`)
		p, ok, err := MachineRegistration()
		if err != nil || !ok || p != want {
			t.Fatalf("direct aii.exe form: got (%q, %v, %v), want (%q, true, nil)", p, ok, err, want)
		}
	})

	t.Run("present-but-incomplete quoted Run value fails closed", func(t *testing.T) {
		setVal(t, `"C:\Custom\aii.exe --machine`)
		p, ok, err := MachineRegistration()
		if err == nil || ok || p != "" {
			t.Fatalf("incomplete quoted value must fail closed, got (%q, %v, %v)", p, ok, err)
		}
	})

	t.Run("blank quoted Run value fails closed", func(t *testing.T) {
		setVal(t, `"   " --machine`)
		p, ok, err := MachineRegistration()
		if err == nil || ok || p != "" {
			t.Fatalf("blank quoted value must fail closed, got (%q, %v, %v)", p, ok, err)
		}
	})
}
