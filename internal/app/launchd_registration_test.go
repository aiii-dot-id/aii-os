package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func registrationIs(t *testing.T, st install.RegistrationState, err error) {
	prev := checkRegistration
	checkRegistration = func() (install.RegistrationState, error) { return st, err }
	t.Cleanup(func() { checkRegistration = prev })
}

func launchdNotices(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	page, err := st.Notices(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, n := range page.Rows {
		if strings.HasPrefix(n.ID, "launchd_") {
			got[n.ID] = n.Content
		}
	}
	return got
}

func TestTheMacsRegistrationCheckTellsTheOperatorWhatItFoundAndDid(t *testing.T) {
	newApp := func(t *testing.T) (*App, *store.Store) {
		st, err := store.NewMemory()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return &App{store: st}, st
	}
	const label = install.Unit + "identity-7"

	t.Run("not launchd's job: nothing", func(t *testing.T) {
		registrationIs(t, install.RegistrationState{}, nil)
		a, st := newApp(t)
		a.checkLaunchdRegistration()
		if got := launchdNotices(t, st); len(got) != 0 {
			t.Fatalf("a host not run as its own job left notices: %v", got)
		}
	})
	t.Run("repaired", func(t *testing.T) {
		registrationIs(t, install.RegistrationState{Label: label, Slot: "identity-7", Repaired: true, Kept: "/x.legacy"}, nil)
		a, st := newApp(t)
		a.checkLaunchdRegistration()
		got := launchdNotices(t, st)
		if len(got) != 1 || got[launchdRepairedNotice] != launchdRepairedSaid {
			t.Fatalf("the repair's notice is %v; want exactly %q", got, launchdRepairedSaid)
		}
	})
	t.Run("hand-edited: the one command, nothing rewritten", func(t *testing.T) {
		registrationIs(t, install.RegistrationState{Label: label, Slot: "identity-7", HandEdited: true}, nil)
		a, st := newApp(t)
		a.checkLaunchdRegistration()
		got := launchdNotices(t, st)
		if len(got) != 1 || got["launchd_stderr_hand_edited"] != "To keep this identity's start-up messages, run: aii register identity-7" {
			t.Fatalf("the hand-edited notice is %v", got)
		}
	})
	t.Run("disabled: told how, never enabled", func(t *testing.T) {
		registrationIs(t, install.RegistrationState{Label: label, Slot: "identity-7", Disabled: true, Enable: "launchctl enable gui/501/" + label}, nil)
		a, st := newApp(t)
		a.checkLaunchdRegistration()
		got := launchdNotices(t, st)
		if len(got) != 1 {
			t.Fatalf("a disabled job left %d notices: %v", len(got), got)
		}
		for id, said := range got {
			if !strings.HasPrefix(id, "launchd_disabled_") || !strings.HasSuffix(said, "run: launchctl enable gui/501/"+label) {
				t.Fatalf("the disabled notice is %s: %q", id, said)
			}
		}
	})
	t.Run("a failed check or repair: said in one line, nothing claimed", func(t *testing.T) {
		registrationIs(t, install.RegistrationState{Label: label, Slot: "identity-7"}, errors.New("write the plist: read-only file system"))
		a, st := newApp(t)
		a.checkLaunchdRegistration()
		got := launchdNotices(t, st)
		if len(got) != 1 {
			t.Fatalf("a failed repair left %d notices: %v", len(got), got)
		}
		for _, said := range got {
			if !strings.Contains(said, "read-only file system") || !strings.HasSuffix(said, "It is as it was.") {
				t.Fatalf("the failure's notice is %q", said)
			}
		}
	})
	t.Run("unverified: never said to be as it was", func(t *testing.T) {
		registrationIs(t, install.RegistrationState{Label: label, Slot: "identity-7", Unverified: true, Kept: "/x.plist.legacy"}, errors.New("the new registration at /x.plist does not read back"))
		a, st := newApp(t)
		a.checkLaunchdRegistration()
		got := launchdNotices(t, st)
		if len(got) != 1 {
			t.Fatalf("an unverified repair left %d notices: %v", len(got), got)
		}
		for id, said := range got {
			if !strings.HasPrefix(id, "launchd_repair_unverified_") || strings.Contains(said, "as it was") || !strings.Contains(said, "/x.plist.legacy") ||
				!strings.HasSuffix(said, "To set it again in full, run: aii register identity-7. That restarts this identity.") {
				t.Fatalf("an unverified repair was told as %s: %q", id, said)
			}
		}
	})
	t.Run("the disabled list unread: said", func(t *testing.T) {
		registrationIs(t, install.RegistrationState{Label: label, Slot: "identity-7", DisabledUnread: "launchctl: exit status 1"}, nil)
		a, st := newApp(t)
		a.checkLaunchdRegistration()
		got := launchdNotices(t, st)
		if len(got) != 1 {
			t.Fatalf("an unread disabled list left %d notices: %v", len(got), got)
		}
		for id, said := range got {
			if !strings.HasPrefix(id, "launchd_disabled_unread_") || !strings.Contains(said, "could not be read") {
				t.Fatalf("an unread disabled list was told as %s: %q", id, said)
			}
		}
	})
	t.Run("under SAFE: nothing, not even the check", func(t *testing.T) {
		called := false
		prev := checkRegistration
		checkRegistration = func() (install.RegistrationState, error) {
			called = true
			return install.RegistrationState{Label: label, Repaired: true}, nil
		}
		t.Cleanup(func() { checkRegistration = prev })
		a, st := newApp(t)
		a.mode.mu.Lock()
		a.mode.mode, a.mode.reason = ModeSafe, "a test's SAFE"
		a.mode.mu.Unlock()
		a.checkLaunchdRegistration()
		if called || len(launchdNotices(t, st)) != 0 {
			t.Fatalf("under SAFE the registration was checked (%v) or a notice left", called)
		}
	})
}
