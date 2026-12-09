//go:build linux && !android

package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// THE ACCOUNT'S STARTUP REGISTRATIONS ARE ITS ENABLED SLOT UNITS: each
// aii-os@<slot> instance its user manager wants, run in ~/.aii/<slot> as
// the template says. The machine units are not slots.
func TestTheAccountsStartupSlotsAreItsEnabledUnits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	wants := filepath.Join(home, ".config", "systemd", "user", "default.target.wants")
	if err := os.MkdirAll(wants, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"aii-os@identity-2.service", MachineUnit, "other.service"} {
		if err := os.Symlink("/usr/lib/systemd/user/x", filepath.Join(wants, name)); err != nil {
			t.Fatal(err)
		}
	}
	slots, err := StartupSlots()
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 1 || slots[0].Slot != "identity-2" || slots[0].Dir != filepath.Join(home, Dir, "identity-2") {
		t.Fatalf("startup slots = %+v", slots)
	}
}

// THE MACHINE SERVICE RESTARTS ALWAYS AND TAKES ITS LINK FROM ITS SOCKET
// UNIT, which holds it owner-only across a restart.
func TestTheMachineUnitsKeepTheirLink(t *testing.T) {
	u := machineUnitFile("/usr/bin/aii")
	for _, want := range []string{`ExecStart="/usr/bin/aii" machine`, "Restart=always", "Requires=" + MachineSocket, "After=" + MachineSocket, "WantedBy=default.target"} {
		if !strings.Contains(u, want) {
			t.Errorf("the service unit lacks %q:\n%s", want, u)
		}
	}
	s := machineSocketFile("/run/user/0/aii-machine/link")
	for _, want := range []string{"ListenStream=/run/user/0/aii-machine/link", "SocketMode=0600", "DirectoryMode=0700", "WantedBy=sockets.target"} {
		if !strings.Contains(s, want) {
			t.Errorf("the socket unit lacks %q:\n%s", want, s)
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	dir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, MachineUnit), []byte(u), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, ok, err := MachineRegistration(); err != nil || !ok || p != "/usr/bin/aii" {
		t.Fatalf("the machine registration reads back: %q, %v, %v", p, ok, err)
	}
}

func TestMachineRegistrationRefusesBlankExecStartProgram(t *testing.T) {
	setup := func(t *testing.T) string {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Cleanup(AccountHomeForTest(home))
		dir := filepath.Join(home, ".config", "systemd", "user")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, MachineUnit)
	}

	for _, tc := range []struct {
		name string
		line string
	}{
		{"empty quotes", `ExecStart="" machine`},
		{"whitespace-only quotes", `ExecStart="   " machine`},
		{"unclosed quote", `ExecStart="/opt/aii/aii machine`},
	} {
		t.Run("malformed/"+tc.name, func(t *testing.T) {
			unit := setup(t)
			if err := os.WriteFile(unit, []byte("[Service]\n"+tc.line+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			p, ok, err := MachineRegistration()
			if err == nil || ok || p != "" {
				t.Fatalf("%s must fail closed, got program=%q registered=%v err=%v", tc.line, p, ok, err)
			}
		})
	}

	t.Run("quoted path containing machine word round-trips", func(t *testing.T) {
		unit := setup(t)
		withWord := "/opt/AII machine tools/aii"
		if err := os.WriteFile(unit, []byte(machineUnitFile(withWord)), 0o644); err != nil {
			t.Fatal(err)
		}
		if p, ok, err := MachineRegistration(); err != nil || !ok || p != withWord {
			t.Fatalf("quoted path containing ' machine': got (%q, %v, %v), want (%q, true, nil)", p, ok, err, withWord)
		}
	})

	t.Run("quoted path preserves leading and trailing spaces", func(t *testing.T) {
		unit := setup(t)
		want := "/opt/aii/ aii "
		if err := os.WriteFile(unit, []byte(machineUnitFile(want)), 0o644); err != nil {
			t.Fatal(err)
		}
		if p, ok, err := MachineRegistration(); err != nil || !ok || p != want {
			t.Fatalf("valid quoted program with spaces: got (%q, %v, %v), want (%q, true, nil)", p, ok, err, want)
		}
	})

	t.Run("unquoted ExecStart remains accepted", func(t *testing.T) {
		unit := setup(t)
		if err := os.WriteFile(unit, []byte("[Service]\nExecStart=/usr/bin/aii machine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if p, ok, err := MachineRegistration(); err != nil || !ok || p != "/usr/bin/aii" {
			t.Fatalf("unquoted ExecStart: got (%q, %v, %v), want (\"/usr/bin/aii\", true, nil)", p, ok, err)
		}
	})
}
