package tools

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func windowsSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("the source file %s is not here: %v", name, err)
	}
	return string(b)
}

func TestTheWindowsStoreProfileComesFromTheAccountsRecord(t *testing.T) {
	src := windowsSource(t, "shell_credentials_windows.go")
	if !strings.Contains(src, "defaultAccountHomeDir()") {
		t.Error("THE STORE LOOKUP DOES NOT CALL THE ACCOUNT'S RECORD (defaultAccountHomeDir)")
	}
	for _, env := range []string{"UserHomeDir", "USERPROFILE"} {
		if strings.Contains(src, env) {
			t.Errorf("THE STORE LOOKUP NAMES %s: the profile must not come from the environment", env)
		}
	}
	if n := strings.Count(src, "\nvar storeAccount = "); n != 1 {
		t.Errorf("the lookup has %d seams named storeAccount, want one", n)
	}
}

func TestTheWholeWindowsTestBinaryIsGivenASyntheticAccount(t *testing.T) {
	main := windowsSource(t, "tools_main_test.go")
	given, run := strings.Index(main, "syntheticStoreAccount()"), strings.Index(main, "m.Run()")
	if given < 0 || run < 0 || given > run {
		t.Error("TestMain does not give the binary its synthetic account before it runs the tests")
	}
	win := windowsSource(t, "tools_main_windows_test.go")
	if !strings.Contains(win, "\tstoreAccount = func()") || !strings.Contains(win, "os.MkdirTemp(") || !strings.Contains(win, "os.Unsetenv(key)") {
		t.Error("the Windows half does not replace the seam with a temporary folder and take the overrides out")
	}
}

func TestTheHostsOwnWindowsSentencesAreAsTheyWere(t *testing.T) {
	src := windowsSource(t, "shell_wall_windows.go")
	for name, said := range map[string]string{
		"wallNoLabel":            `"a place the host keeps could not be labelled"`,
		"wallKeptInLow":          `"a file the host keeps lies directly in a folder your shell may write"`,
		"wallKeptReadableParent": `"a secret the host keeps would become readable when replaced in its folder"`,
		"wallKeptRemedy":         `"; your operator can move it"`,
	} {
		if !regexp.MustCompile(`\n\t` + name + ` += ` + regexp.QuoteMeta(said) + `\n`).MatchString(src) {
			t.Errorf("the host's sentence %s is not %s any more", name, said)
		}
	}
}

func TestTheWindowsBrowserStoresAreOffByTheirOneSwitch(t *testing.T) {
	src := windowsSource(t, "shell_credentials_windows.go")
	if !strings.Contains(src, "\nvar keepBrowserStores = false\n") {
		t.Error("THE BROWSER GROUP'S SWITCH IS NOT OFF (var keepBrowserStores = false)")
	}
	if n := strings.Count(src, "keepBrowserStores = "); n != 1 {
		t.Errorf("the switch is set in %d places, want one", n)
	}
	roaming, local := windowsBrowserStores()
	if len(roaming) != 1 || len(local) != 9 {
		t.Errorf("the browser group is no longer whole in the source: %d roaming, %d local", len(roaming), len(local))
	}
}

func TestTheWindowsStorePassCoversEveryEntryAndFollowsALink(t *testing.T) {
	src := windowsSource(t, "shell_wall_stores_windows.go")
	for _, want := range []string{"fileperm.CoverTree(target)", "target = firewall.ResolvePath(listed)", "if isLink(fi) {"} {
		if !strings.Contains(src, want) {
			t.Errorf("THE STORES' PASS DOES NOT SAY %q", want)
		}
	}
	for _, not := range []string{"EvalSymlinks", "wallNoLabel", "wallKeptInLow", "wallKeptReadableParent", "wallKeptRemedy"} {
		if strings.Contains(src, not) {
			t.Errorf("THE STORES' PASS NAMES %s", not)
		}
	}
	if wall := windowsSource(t, "shell_wall_windows.go"); !strings.Contains(wall, "h.keepStores(inLow)") {
		t.Error("the wall does not run the stores' pass")
	}
}
