//go:build darwin && !ios

package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheHostRepairsOnlyTheExactLegacyRegistration(t *testing.T) {
	type rig struct{ home, slot, label, path string }
	setup := func(t *testing.T, body func(label, exe, slot string) string) rig {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("SUDO_USER", "")
		slot := filepath.Join(home, Dir, "identity-7")
		if err := os.MkdirAll(slot, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Chdir(slot)
		label := Unit + "identity-7"
		t.Setenv("XPC_SERVICE_NAME", label)
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		agents := filepath.Join(home, agentDirRel)
		if err := os.MkdirAll(agents, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(agents, label+".plist")
		if err := os.WriteFile(path, []byte(body(label, exe, slot)), 0o644); err != nil {
			t.Fatal(err)
		}
		prev := printDisabled
		printDisabled = func(string) (string, error) { return "disabled services = {\n}\n", nil }
		t.Cleanup(func() { printDisabled = prev })
		return rig{home, slot, label, path}
	}
	legacy := func(processType string) func(label, exe, slot string) string {
		return func(label, exe, slot string) string {
			s := agentPlist(label, exe, slot)
			i := strings.Index(s, "\t<key>StandardErrorPath</key>")
			j := strings.Index(s, "\t<key>RunAtLoad</key>")
			s = s[:i] + s[j:]
			return strings.Replace(s, "<string>"+agentProcessType+"</string>", "<string>"+processType+"</string>", 1)
		}
	}
	read := func(t *testing.T, p string) string {
		t.Helper()
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	for _, pt := range legacyProcessTypes {
		t.Run("legacy "+pt+": repaired, old kept, new read back", func(t *testing.T) {
			r := setup(t, legacy(pt))
			old := read(t, r.path)
			st, err := CheckRegistration()
			if err != nil || !st.Repaired || st.HandEdited {
				t.Fatalf("the legacy plist was not repaired: %+v, %v", st, err)
			}
			if got := read(t, r.path); got != agentPlist(r.label, mustExe(t), r.slot) {
				t.Fatalf("the repaired plist is not Register's own text:\n%s", got)
			}
			if got := read(t, r.path+".legacy"); got != old {
				t.Fatalf("the old plist was not kept as it was")
			}
			if fi, err := os.Stat(filepath.Join(r.slot, "log")); err != nil || !fi.IsDir() {
				t.Fatalf("the slot's log folder was not made first: %v", err)
			}
		})
	}
	t.Run("hand-edited: left alone", func(t *testing.T) {
		r := setup(t, func(label, exe, slot string) string {
			return strings.Replace(legacy(agentProcessType)(label, exe, slot), "\t<key>RunAtLoad</key>",
				"\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>X</key>\n\t\t<string>1</string>\n\t</dict>\n\t<key>RunAtLoad</key>", 1)
		})
		before := read(t, r.path)
		st, err := CheckRegistration()
		if err != nil || st.Repaired || !st.HandEdited || read(t, r.path) != before {
			t.Fatalf("a hand-edited plist was touched or not reported: %+v, %v", st, err)
		}
		if _, err := os.Stat(r.path + ".legacy"); !os.IsNotExist(err) {
			t.Fatalf("a .legacy copy was made for a plist that was not repaired: %v", err)
		}
	})
	t.Run("another program named: left alone", func(t *testing.T) {
		r := setup(t, func(label, _, slot string) string { return legacy(agentProcessType)(label, "/usr/bin/true", slot) })
		before := read(t, r.path)
		st, _ := CheckRegistration()
		if st.Repaired || !st.HandEdited || read(t, r.path) != before {
			t.Fatalf("a plist naming another program was rewritten: %+v", st)
		}
	})
	t.Run("current form: untouched", func(t *testing.T) {
		r := setup(t, func(label, exe, slot string) string { return agentPlist(label, exe, slot) })
		before := read(t, r.path)
		st, err := CheckRegistration()
		if err != nil || st.Repaired || st.HandEdited || read(t, r.path) != before {
			t.Fatalf("the current plist was touched: %+v, %v", st, err)
		}
	})
	t.Run("a write that fails leaves the old registration", func(t *testing.T) {
		r := setup(t, legacy(agentProcessType))
		before := read(t, r.path)
		agents := filepath.Dir(r.path)
		if err := os.Chmod(agents, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(agents, 0o755) })
		st, err := CheckRegistration()
		if err == nil || st.Repaired || read(t, r.path) != before {
			t.Fatalf("a failed write was not reported, or changed the plist: %+v, %v", st, err)
		}
	})
	t.Run("the old registration's copy published, then its write fails: said, the registration in force untouched", func(t *testing.T) {
		r := setup(t, legacy(agentProcessType))
		before := read(t, r.path)
		afterPublish = func(p string) error {
			if p == r.path+".legacy" {
				return errors.New("the directory entry could not be synced")
			}
			return nil
		}
		t.Cleanup(func() { afterPublish = nil })
		st, err := CheckRegistration()
		if err == nil || st.Repaired || st.Unverified || st.Kept != r.path+".legacy" || !strings.Contains(err.Error(), "not proven durable") {
			t.Fatalf("a kept copy that published and then failed was not said as such: %+v, %v", st, err)
		}
		if read(t, r.path) != before {
			t.Fatal("the registration in force was changed after its copy's write failed")
		}
	})
	t.Run("published, then the write fails: unverified, never said to be as it was", func(t *testing.T) {
		r := setup(t, legacy(agentProcessType))
		afterPublish = func(p string) error {
			if p == r.path {
				return errors.New("the directory entry could not be synced")
			}
			return nil
		}
		t.Cleanup(func() { afterPublish = nil })
		st, err := CheckRegistration()
		if err == nil || !st.Unverified || st.Repaired || st.Kept == "" {
			t.Fatalf("a write that published and then failed was not reported as unverified: %+v, %v", st, err)
		}
		if _, err := os.Stat(st.Kept); err != nil {
			t.Fatalf("the old registration was not kept: %v", err)
		}
	})
	t.Run("published, then the read-back fails: unverified", func(t *testing.T) {
		r := setup(t, legacy(agentProcessType))
		prev := readBack
		readBack = func(p string) ([]byte, error) {
			if p == r.path {
				return nil, errors.New("input/output error")
			}
			return prev(p)
		}
		t.Cleanup(func() { readBack = prev })
		st, err := CheckRegistration()
		if err == nil || !st.Unverified || st.Repaired {
			t.Fatalf("a failed read-back was not reported as unverified: %+v, %v", st, err)
		}
	})
	t.Run("the disabled list does not read: said, not taken as enabled", func(t *testing.T) {
		setup(t, func(label, exe, slot string) string { return agentPlist(label, exe, slot) })
		printDisabled = func(string) (string, error) { return "", errors.New("launchctl: exit status 1") }
		st, err := CheckRegistration()
		if err != nil || st.Disabled || st.DisabledUnread == "" {
			t.Fatalf("an unread disabled list was taken as an answer: %+v, %v", st, err)
		}
	})
	t.Run("helpers that never answer: the check ends, reported as incomplete", func(t *testing.T) {
		r := setup(t, legacy(agentProcessType))

		printDisabled = printDisabledAsShipped
		started := filepath.Join(r.home, "started")
		hang := filepath.Join(r.home, "hang")
		if err := os.WriteFile(hang, []byte("#!/bin/sh\necho \"$0 $1\" >> '"+started+"'\nexec sleep 60\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		prevWait, prevPlutil, prevLaunchctl := registrationWait, plutilProgram, launchctlProgram
		registrationWait, plutilProgram, launchctlProgram = 300*time.Millisecond, hang, hang
		t.Cleanup(func() { registrationWait, plutilProgram, launchctlProgram = prevWait, prevPlutil, prevLaunchctl })
		before := read(t, r.path)
		began := time.Now()
		st, err := CheckRegistration()
		if took := time.Since(began); took > 5*time.Second {
			t.Fatalf("the check waited %v on helpers that never answer", took)
		}
		if n := strings.Count(read(t, started), "\n"); n != 2 {
			t.Fatalf("both helpers must have started and been given up on; %d started:\n%s", n, read(t, started))
		}
		if !errors.Is(err, errNoAnswerInTime) || st.Repaired || !strings.Contains(st.DisabledUnread, errNoAnswerInTime.Error()) || read(t, r.path) != before {
			t.Fatalf("a check whose helpers never answered was not reported as timed out, or changed the plist: %+v, %v", st, err)
		}
	})
	t.Run("disabled: reported with the command, never enabled", func(t *testing.T) {
		r := setup(t, func(label, exe, slot string) string { return agentPlist(label, exe, slot) })
		printDisabled = func(string) (string, error) {
			return "disabled services = {\n\t\"" + r.label + "\" => disabled\n\t\"com.other\" => enabled\n}\n", nil
		}
		st, err := CheckRegistration()
		if err != nil || !st.Disabled || !strings.HasSuffix(st.Enable, "/"+r.label) || !strings.HasPrefix(st.Enable, "launchctl enable gui/") {
			t.Fatalf("a disabled job was not reported with its command: %+v, %v", st, err)
		}
	})
	t.Run("not launchd's job: nothing", func(t *testing.T) {
		setup(t, legacy(agentProcessType))
		t.Setenv("XPC_SERVICE_NAME", "com.apple.Terminal")
		st, err := CheckRegistration()
		if err != nil || st.Label != "" || st.Repaired {
			t.Fatalf("a process that is not the slot's job checked a registration: %+v, %v", st, err)
		}
	})
}

var printDisabledAsShipped = printDisabled

func mustExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}
