package tools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func testSubstratePolicy(dataDir string) *firewall.Policy {
	p := firewall.DefaultPolicy()
	p.SetPlaces([]*firewall.Rule{{
		ID:       "sub.test-data",
		Kind:     firewall.KindSubstrate,
		Path:     dataDir,
		Reason:   "kept",
		Enforced: true,
	}})
	return p
}

func shellDefDescription(t *testing.T, r *Registry, safe bool) string {
	t.Helper()
	for _, d := range r.ToolDefinitionsIn(64, safe) {
		if d.Function.Name == "shell" {
			return d.Function.Description
		}
	}
	t.Fatal("shell tool missing from ToolDefinitionsIn")
	return ""
}

func shellDescriptionInDirect(t *testing.T, r *Registry, safe bool) string {
	t.Helper()
	sh, ok := r.Get("shell")
	if !ok {
		t.Fatal("shell tool missing from registry")
	}
	sd, ok := sh.(safeAwareDescriber)
	if !ok {
		t.Fatal("shell tool does not implement safeAwareDescriber")
	}
	return sd.DescriptionIn(safe)
}

func expectedCoveredShellSentence() string {
	return shellAccountHomeSuffixFor(AccountHomeCovered, false, AccountHomeWarningScope)
}

func TestAccountHomeReachMatrixAndToolDefinitionsIn(t *testing.T) {
	base := t.TempDir()
	acctHome := filepath.Join(base, "account-home")
	outsideSandbox := filepath.Join(base, "slot-outside", "home")
	outsideData := filepath.Join(base, "slot-outside", "data")
	nestedSandbox := filepath.Join(acctHome, ".aii", "slot", "home")
	nestedData := filepath.Join(acctHome, ".aii", "slot", "data")
	subProject := filepath.Join(acctHome, "projects", "app")
	siblingPrefix := filepath.Join(base, "account-home2")
	for _, dir := range []string{acctHome, outsideSandbox, outsideData, nestedSandbox, nestedData, subProject, siblingPrefix} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	restore := AccountHomeDirForTest(func() (string, error) { return acctHome, nil })
	defer restore()

	wantCovered := expectedCoveredShellSentence()

	t.Run("primary_equals_and_ancestor_of_home", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			root string
		}{
			{"primary_equals_home", acctHome},
			{"primary_ancestor_of_home", base},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := NewRegistry(tc.root, testSubstratePolicy(outsideData), Timeouts{})
				if got := r.AccountHomeReach(); got != AccountHomeCovered {
					t.Fatalf("AccountHomeReach() = %q, want %q", got, AccountHomeCovered)
				}
				desc := shellDefDescription(t, r, false)
				if !strings.Contains(desc, wantCovered) {
					t.Fatalf("shell description missing covered warning: %q", desc)
				}
			})
		}
	})

	t.Run("admitted_broad_extra_and_removal", func(t *testing.T) {
		r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
		if got := r.AccountHomeReach(); got != AccountHomeNarrow {
			t.Fatalf("before grant: AccountHomeReach() = %q, want %q", got, AccountHomeNarrow)
		}
		if reason := r.RootRejectionReason(acctHome); reason != "" {
			t.Fatalf("expected synthetic home to be admissible when primary/kept lie outside, got refusal %q", reason)
		}
		r.SetExtraRoots([]string{acctHome})
		if got := r.AccountHomeReach(); got != AccountHomeCovered {
			t.Fatalf("after grant: AccountHomeReach() = %q, want %q", got, AccountHomeCovered)
		}
		if desc := shellDefDescription(t, r, false); !strings.Contains(desc, wantCovered) {
			t.Fatalf("shell description missing covered warning after broad extra: %q", desc)
		}

		r.SetExtraRoots(nil)
		if got := r.AccountHomeReach(); got != AccountHomeNarrow {
			t.Fatalf("after removal: AccountHomeReach() = %q, want %q", got, AccountHomeNarrow)
		}
		if desc := shellDefDescription(t, r, false); strings.Contains(desc, wantCovered) {
			t.Fatalf("shell description still warns after removing broad extra: %q", desc)
		}
	})

	t.Run("rejected_broad_extra_on_nested_slot", func(t *testing.T) {
		r := NewRegistry(nestedSandbox, testSubstratePolicy(nestedData), Timeouts{})
		if reason := r.RootRejectionReason(acctHome); reason == "" {
			t.Fatalf("expected admit.go to refuse granting %q containing nested sandbox %q", acctHome, nestedSandbox)
		}
		r.SetExtraRoots([]string{acctHome})
		_, extras := r.Roots()
		if len(extras) != 0 {
			t.Fatalf("refused broad extra was admitted: %v", extras)
		}
		if got := r.AccountHomeReach(); got != AccountHomeNarrow {
			t.Fatalf("AccountHomeReach() = %q, want %q", got, AccountHomeNarrow)
		}
		if desc := shellDefDescription(t, r, false); strings.Contains(desc, wantCovered) {
			t.Fatalf("shell description should stay narrow after refused extra: %q", desc)
		}
	})

	t.Run("narrow_controls_and_ignores_HOME_env", func(t *testing.T) {
		t.Setenv("HOME", outsideSandbox)
		r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
		r.SetExtraRoots([]string{subProject, siblingPrefix})
		if got := r.AccountHomeReach(); got != AccountHomeNarrow {
			t.Fatalf("AccountHomeReach() = %q, want %q", got, AccountHomeNarrow)
		}
		desc := shellDefDescription(t, r, false)
		if strings.Contains(desc, wantCovered) || strings.Contains(desc, shellAccountHomeUnknownSentence) || strings.Contains(desc, shellAccountHomeOffSentence) {
			t.Fatalf("narrow roots should add no account-home suffix: %q", desc)
		}
	})

	t.Run("unavailable_home_lookup_is_unknown", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			fn   func() (string, error)
		}{
			{"lookup_error", func() (string, error) { return "", errors.New("passwd unavailable") }},
			{"empty_home", func() (string, error) { return "", nil }},
			{"relative_home", func() (string, error) { return "relative/home", nil }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				undo := AccountHomeDirForTest(tc.fn)
				defer undo()
				r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
				if got := r.AccountHomeReach(); got != AccountHomeUnknown {
					t.Fatalf("AccountHomeReach() = %q, want %q", got, AccountHomeUnknown)
				}
				desc := shellDefDescription(t, r, false)
				if !strings.Contains(desc, shellAccountHomeUnknownSentence) {
					t.Fatalf("shell description missing unknown neutral line: %q", desc)
				}
				if strings.Contains(desc, wantCovered) {
					t.Fatalf("unknown state must not emit covered warning: %q", desc)
				}
			})
		}
	})

	t.Run("safe_transition_and_single_snapshot", func(t *testing.T) {
		safeNow := false
		r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
		r.SetSafeSource(func() (string, bool) { return "test", safeNow })
		r.SetFirstBootRoots([]string{subProject})
		r.SetExtraRoots([]string{acctHome})

		if got := r.AccountHomeReach(); got != AccountHomeCovered {
			t.Fatalf("normal mode AccountHomeReach() = %q, want %q", got, AccountHomeCovered)
		}
		if desc := shellDefDescription(t, r, false); !strings.Contains(desc, wantCovered) {
			t.Fatalf("safe=false description missing covered warning: %q", desc)
		}

		for _, d := range r.ToolDefinitionsIn(64, true) {
			if d.Function.Name == "shell" {
				t.Fatal("shell must not be offered in SAFE ToolDefinitionsIn")
			}
		}
		if desc := shellDescriptionInDirect(t, r, true); strings.Contains(desc, wantCovered) {
			t.Fatalf("DescriptionIn(true) ignored safe snapshot and leaked normal-mode warning: %q", desc)
		}

		safeNow = true
		if got := r.AccountHomeReach(); got != AccountHomeNarrow {
			t.Fatalf("SAFE mode AccountHomeReach() = %q, want %q", got, AccountHomeNarrow)
		}

		if desc := shellDefDescription(t, r, false); !strings.Contains(desc, wantCovered) {
			t.Fatalf("ToolDefinitionsIn(room, false) ignored safe snapshot while live SAFE=true: %q", desc)
		}
	})

	t.Run("sandbox_off_with_narrow_roots_is_never_narrow_and_omits_outside_wall", func(t *testing.T) {
		safeNow := false
		r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
		r.SetSafeSource(func() (string, bool) { return "test", safeNow })
		r.SetExtraRoots([]string{subProject})

		if off, reach, _ := r.AccountHomeState(); off || reach != AccountHomeNarrow {
			t.Fatalf("walled narrow roots: AccountHomeState() = (%v, %q), want (false, narrow)", off, reach)
		}
		r.SetSandboxOff(true)
		off, reach, _ := r.AccountHomeState()
		if !off || reach != AccountHomeCovered {
			t.Fatalf("sandbox off with narrow roots: AccountHomeState() = (%v, %q), want (true, covered)", off, reach)
		}
		desc := shellDefDescription(t, r, false)
		if !strings.Contains(desc, shellAccountHomeOffSentence) {
			t.Fatalf("sandbox off shell description missing off sentence: %q", desc)
		}
		if strings.Contains(desc, "outside the wall") || strings.Contains(desc, "behind the operating system's wall") {
			t.Fatalf("sandbox off shell description must not claim an active wall or say outside the wall: %q", desc)
		}

		safeNow = true
		if offSafe, reachSafe, _ := r.AccountHomeState(); offSafe || reachSafe != AccountHomeNarrow {
			t.Fatalf("SAFE over sandbox_off with narrow roots: AccountHomeState() = (%v, %q), want (false, narrow)", offSafe, reachSafe)
		}
	})
}

func TestShellAccountHomeSuffixPlatformGating(t *testing.T) {

	linux := shellAccountHomeSuffixFor(AccountHomeCovered, false, "linux")
	if !strings.Contains(linux, "terminal opens outside the wall") {
		t.Fatalf("Linux covered suffix missing earned terminal wording: %q", linux)
	}

	mac := shellAccountHomeSuffixFor(AccountHomeCovered, false, "darwin")
	if !strings.Contains(mac, "home folder granted") || !strings.Contains(mac, "shell settings files") {
		t.Fatalf("macOS covered suffix missing the measured-scope wording: %q", mac)
	}
	if strings.Contains(mac, "outside the wall") || strings.Contains(mac, "later") || strings.Contains(mac, "terminal") {
		t.Fatalf("macOS covered suffix must not claim startup/login effect outside the wall: %q", mac)
	}

	win := shellAccountHomeSuffixFor(AccountHomeCovered, false, "windows")
	wantWin := "With shell write access to this account's local home, commands can change files in its standard PowerShell profile and Startup locations."
	if !strings.Contains(win, wantWin) {
		t.Fatalf("Windows covered suffix = %q, want %q", win, wantWin)
	}
	if strings.Contains(win, "outside the wall") || strings.Contains(win, "later") || strings.Contains(win, "runs") || strings.Contains(win, "terminal") {
		t.Fatalf("Windows covered suffix must not claim startup/login execution: %q", win)
	}

	prevLocality := windowsVolumeLocality
	defer func() { windowsVolumeLocality = prevLocality }()

	sameDrive := `Z:\Users\Alice`
	windowsVolumeLocality = func(string) windowsVolumeKind { return windowsVolumeLocal }
	if got := accountHomeWarningScopeFor("windows", sameDrive, sameDrive); got != "windows" {
		t.Fatalf("local-volume %q scope = %q, want windows", sameDrive, got)
	}
	if got := shellAccountHomeSuffixFor(AccountHomeCovered, false, accountHomeWarningScopeFor("windows", sameDrive, sameDrive)); !strings.Contains(got, wantWin) {
		t.Fatalf("local-volume %q suffix = %q, want Windows local sentence", sameDrive, got)
	}
	for _, tc := range []struct {
		label string
		kind  windowsVolumeKind
	}{
		{"remote mapped drive", windowsVolumeRemote},
		{"unknown/unclassifiable volume", windowsVolumeUnknown},
	} {
		windowsVolumeLocality = func(string) windowsVolumeKind { return tc.kind }
		gotScope := accountHomeWarningScopeFor("windows", sameDrive, sameDrive)
		if gotScope != "neutral" {
			t.Fatalf("%s (%q) scope = %q, want neutral", tc.label, sameDrive, gotScope)
		}
		gotSuffix := shellAccountHomeSuffixFor(AccountHomeCovered, false, gotScope)
		if strings.Contains(gotSuffix, "PowerShell") || !strings.Contains(gotSuffix, "no promise about the account's own settings files") {
			t.Fatalf("%s (%q) suffix = %q, want neutral wording", tc.label, sameDrive, gotSuffix)
		}
	}

	windowsVolumeLocality = func(p string) windowsVolumeKind {
		if p == `C:\Users\Alice` {
			return windowsVolumeLocal
		}
		return windowsVolumeRemote
	}
	if got := accountHomeWarningScopeFor("windows", `C:\Users\Alice`, sameDrive); got != "neutral" {
		t.Fatalf("local raw + remote resolved scope = %q, want neutral", got)
	}

	windowsVolumeLocality = func(string) windowsVolumeKind { return windowsVolumeLocal }
	for _, remote := range []string{`\\fileserver\users\alice`, `//fileserver/users/alice`, `\\?\UNC\fileserver\users\alice`} {
		if got := accountHomeWarningScopeFor("windows", remote, remote); got != "neutral" {
			t.Fatalf("remote Windows home %q scope = %q, want neutral", remote, got)
		}
	}
	windowsVolumeLocality = prevLocality

	neutral := shellAccountHomeSuffixFor(AccountHomeCovered, false, "neutral")
	if !strings.Contains(neutral, "no promise about the account's own settings files") {
		t.Fatalf("neutral covered suffix missing the neutral wording: %q", neutral)
	}
	if strings.Contains(neutral, "terminal") || strings.Contains(neutral, "outside the wall") {
		t.Fatalf("neutral covered suffix leaked Linux terminal specifics: %q", neutral)
	}

	for _, scope := range []string{"linux", "darwin", "windows", "neutral"} {
		off := shellAccountHomeSuffixFor(AccountHomeCovered, true, scope)
		if off != shellAccountHomeOffSentence || strings.Contains(off, "outside the wall") {
			t.Fatalf("sandbox-off suffix (scope=%q) = %q, want %q without outside the wall", scope, off, shellAccountHomeOffSentence)
		}
	}

	wantScope := "neutral"
	switch runtime.GOOS {
	case "linux":
		wantScope = "linux"
	case "darwin":
		wantScope = "darwin"
	case "windows":
		wantScope = "windows"
	}
	if AccountHomeWarningScope != wantScope {
		t.Fatalf("AccountHomeWarningScope on %s = %q, want %q", runtime.GOOS, AccountHomeWarningScope, wantScope)
	}
}

func TestToolDefinitionsInUsesSingleSafeSnapshotAndOneHomeLookup(t *testing.T) {
	base := t.TempDir()
	acctHome := filepath.Join(base, "account-home")
	outsideSandbox := filepath.Join(base, "slot-outside", "home")
	outsideData := filepath.Join(base, "slot-outside", "data")
	for _, dir := range []string{acctHome, outsideSandbox, outsideData} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	var homeLookups int
	restore := AccountHomeDirForTest(func() (string, error) {
		homeLookups++
		return acctHome, nil
	})
	defer restore()

	var safeCalls int
	r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
	r.SetSafeSource(func() (string, bool) {
		safeCalls++
		return "test", false
	})
	r.SetExtraRoots([]string{acctHome})
	safeCalls = 0
	homeLookups = 0

	wantCovered := expectedCoveredShellSentence()
	descFalse := shellDefDescription(t, r, false)
	if !strings.Contains(descFalse, wantCovered) {
		t.Fatalf("safe=false shell description missing covered warning: %q", descFalse)
	}
	if safeCalls != 0 {
		t.Fatalf("ToolDefinitionsIn(room, false) read live SAFE callback %d times, want 0", safeCalls)
	}
	if homeLookups != 1 {
		t.Fatalf("ToolDefinitionsIn(room, false) performed %d home lookups for shell, want 1", homeLookups)
	}

	homeLookups = 0
	for _, d := range r.ToolDefinitionsIn(64, true) {
		if d.Function.Name == "shell" {
			t.Fatal("shell should be omitted in SAFE ToolDefinitionsIn")
		}
	}
	if safeCalls != 0 {
		t.Fatalf("ToolDefinitionsIn(room, true) read live SAFE callback %d times, want 0", safeCalls)
	}
	descTrue := shellDescriptionInDirect(t, r, true)
	if strings.Contains(descTrue, wantCovered) {
		t.Fatalf("DescriptionIn(true) leaked normal-mode warning: %q", descTrue)
	}
	if safeCalls != 0 {
		t.Fatalf("DescriptionIn(true) read live SAFE callback %d times, want 0", safeCalls)
	}
	if homeLookups != 1 {
		t.Fatalf("DescriptionIn(true) performed %d home lookups, want 1", homeLookups)
	}
}

func TestAccountHomeFromPasswdRecordProvenance(t *testing.T) {
	base := t.TempDir()
	acctHome := filepath.Join(base, "recorded-home")
	outsideSandbox := filepath.Join(base, "slot", "home")
	outsideData := filepath.Join(base, "slot", "data")
	for _, dir := range []string{acctHome, outsideSandbox, outsideData} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("passwd_parser_exact_unix_records_including_trailing_space", func(t *testing.T) {
		passwd := "# comment\nroot:x:0:0:root:/root:/bin/sh\nalice:x:1000:1000:Alice:/home/alice:/bin/bash\nspaced:x:1001:1001:Spaced:/home/spaced :/bin/bash\n"
		got, err := accountHomeFromPasswd(strings.NewReader(passwd), 1000)
		if err != nil || got != "/home/alice" {
			t.Fatalf("uid 1000 = (%q, %v), want (/home/alice, nil)", got, err)
		}
		gotSpaced, err := accountHomeFromPasswd(strings.NewReader(passwd), 1001)
		if err != nil || gotSpaced != "/home/spaced " {
			t.Fatalf("uid 1001 trailing space = (%q, %v), want (%q, nil)", gotSpaced, err, "/home/spaced ")
		}
		if _, err := accountHomeFromPasswd(strings.NewReader(passwd), 9999); err == nil {
			t.Fatal("missing uid 9999 succeeded, want error")
		}
	})

	t.Run("missing_record_with_env_is_unknown", func(t *testing.T) {
		t.Setenv("HOME", outsideSandbox)
		t.Setenv("USER", "envuser")
		passwd := "# comment\nroot:x:0:0:root:/root:/bin/sh\nother:x:2000:2000::/home/other:/bin/sh\n"
		undo := AccountHomeDirForTest(func() (string, error) {
			return accountHomeFromPasswd(strings.NewReader(passwd), 1000)
		})
		defer undo()

		r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
		if got := r.AccountHomeReach(); got != AccountHomeUnknown {
			t.Fatalf("missing passwd record with populated HOME/USER = %q, want %q", got, AccountHomeUnknown)
		}
	})

	t.Run("injected_native_record_narrow_and_covered", func(t *testing.T) {
		t.Setenv("HOME", outsideSandbox)
		undo := AccountHomeDirForTest(func() (string, error) {
			return acctHome, nil
		})
		defer undo()

		r := NewRegistry(outsideSandbox, testSubstratePolicy(outsideData), Timeouts{})
		if got := r.AccountHomeReach(); got != AccountHomeNarrow {
			t.Fatalf("narrow root against recorded home = %q, want %q", got, AccountHomeNarrow)
		}
		r.SetExtraRoots([]string{acctHome})
		if got := r.AccountHomeReach(); got != AccountHomeCovered {
			t.Fatalf("broad extra matching recorded home = %q, want %q", got, AccountHomeCovered)
		}
	})

	t.Run("trailing_space_directory_distinguished_on_unix", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows Win32 paths strip trailing spaces in directory names")
		}
		noSpace := filepath.Join(base, "home-trail")
		withSpace := filepath.Join(base, "home-trail ")
		for _, dir := range []string{noSpace, withSpace} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		undo := AccountHomeDirForTest(func() (string, error) {
			return withSpace, nil
		})
		defer undo()

		rNoSpace := NewRegistry(noSpace, testSubstratePolicy(outsideData), Timeouts{})
		if got := rNoSpace.AccountHomeReach(); got != AccountHomeNarrow {
			t.Fatalf("non-spaced root %q vs spaced home %q = %q, want %q", noSpace, withSpace, got, AccountHomeNarrow)
		}
		rWithSpace := NewRegistry(withSpace, testSubstratePolicy(outsideData), Timeouts{})
		if got := rWithSpace.AccountHomeReach(); got != AccountHomeCovered {
			t.Fatalf("exact spaced root %q vs spaced home %q = %q, want %q", withSpace, withSpace, got, AccountHomeCovered)
		}
	})

	t.Run("default_os_record_ignores_HOME_env", func(t *testing.T) {
		t.Setenv("HOME", outsideSandbox)
		got, err := defaultAccountHomeDir()
		if err != nil {
			if runtime.GOOS == "darwin" {
				t.Fatalf("defaultAccountHomeDir() native account lookup failed on darwin: %v", err)
			}
			return
		}
		if runtime.GOOS == "darwin" {
			if got == "" {
				t.Fatal("defaultAccountHomeDir() returned an empty home on darwin")
			}
			if !filepath.IsAbs(got) {
				t.Fatal("defaultAccountHomeDir() returned a relative home on darwin")
			}
		}
		if resolveForContainment(got) == resolveForContainment(outsideSandbox) {
			t.Fatal("defaultAccountHomeDir() returned the mutated HOME env instead of the OS account record")
		}
	})
}

func TestAccountHomeStateSingleObservationToggle(t *testing.T) {
	base := t.TempDir()
	acctHome := filepath.Join(base, "acct-home")
	narrowRoot := filepath.Join(base, "narrow-sandbox")
	dataDir := filepath.Join(base, "data")
	for _, dir := range []string{acctHome, narrowRoot, dataDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	undo := AccountHomeDirForTest(func() (string, error) { return acctHome, nil })
	defer undo()

	r := NewRegistry(narrowRoot, testSubstratePolicy(dataDir), Timeouts{})
	rawSh, gotSh := r.Get("shell")
	if !gotSh {
		t.Fatal("shell tool not registered")
	}
	sh, ok := rawSh.(*ShellTool)
	if !ok {
		t.Fatalf("shell tool type = %T, want *ShellTool", rawSh)
	}

	r.SetSandboxOff(true)
	off, reach, _ := r.AccountHomeState()
	if !off || reach != AccountHomeCovered {
		t.Fatalf("sandbox off with narrow root: got (off=%v, reach=%q), want (true, %q)", off, reach, AccountHomeCovered)
	}
	descOff := sh.DescriptionIn(false)
	if !strings.Contains(descOff, strings.TrimSpace(shellAccountHomeOffSentence)) {
		t.Fatalf("sandbox-off shell description missing off sentence: %q", descOff)
	}
	if strings.Contains(descOff, "outside the wall") {
		t.Fatalf("sandbox-off shell description must not say outside the wall: %q", descOff)
	}

	r.SetSandboxOff(false)
	off, reach, _ = r.AccountHomeState()
	if off || reach != AccountHomeNarrow {
		t.Fatalf("sandbox back on with narrow root: got (off=%v, reach=%q), want (false, %q)", off, reach, AccountHomeNarrow)
	}
	descOn := sh.DescriptionIn(false)
	if strings.Contains(descOn, strings.TrimSpace(shellAccountHomeOffSentence)) ||
		strings.Contains(descOn, strings.TrimSpace(shellAccountHomeCoveredLinuxSentence)) ||
		strings.Contains(descOn, strings.TrimSpace(shellAccountHomeCoveredMacSentence)) ||
		strings.Contains(descOn, strings.TrimSpace(shellAccountHomeCoveredWindowsSentence)) ||
		strings.Contains(descOn, strings.TrimSpace(shellAccountHomeCoveredNeutralSentence)) {
		t.Fatalf("narrow-root on shell description unexpectedly carries home warning: %q", descOn)
	}

	var calls int
	probe := &ShellTool{
		accountHomeState: func(safe bool) (bool, AccountHomeReach, string) {
			calls++
			if calls == 1 {
				r.SetSandboxOff(false)
				return true, AccountHomeCovered, AccountHomeWarningScope
			}
			return r.AccountHomeStateIn(safe)
		},
	}
	first := probe.DescriptionIn(false)
	if calls != 1 {
		t.Fatalf("DescriptionIn observed state %d times, want 1", calls)
	}
	if !strings.Contains(first, strings.TrimSpace(shellAccountHomeOffSentence)) {
		t.Fatalf("first off observation missing off sentence: %q", first)
	}
	if strings.Contains(first, "outside the wall") {
		t.Fatalf("first off observation must not say outside the wall: %q", first)
	}
	second := probe.DescriptionIn(false)
	if calls != 2 {
		t.Fatalf("second DescriptionIn total observations = %d, want 2", calls)
	}
	if strings.Contains(second, strings.TrimSpace(shellAccountHomeOffSentence)) {
		t.Fatalf("second on/narrow observation carried off sentence: %q", second)
	}
}
