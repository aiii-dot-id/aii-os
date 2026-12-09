package tools

import (
	"slices"
	"strings"
	"testing"
)

func TestTheWindowsCredentialStoreListIsWhatItSays(t *testing.T) {
	const profile = `C:\Users\op`
	none := func(string) string { return "" }
	plain := []string{
		`C:\Users\op\.aws`, `C:\Users\op\.azure`, `C:\Users\op\.config\gcloud`, `C:\Users\op\.config\git\credentials`,
		`C:\Users\op\.git-credentials`, `C:\Users\op\.gnupg`, `C:\Users\op\.netrc`, `C:\Users\op\.ssh`,
		`C:\Users\op\AppData\Roaming\gcloud`, `C:\Users\op\AppData\Roaming\gnupg`, `C:\Users\op\_netrc`,
	}
	browser := []string{
		`C:\Users\op\AppData\Local\Chromium\User Data`,
		`C:\Users\op\AppData\Local\Google\Chrome Beta\User Data`, `C:\Users\op\AppData\Local\Google\Chrome Dev\User Data`,
		`C:\Users\op\AppData\Local\Google\Chrome SxS\User Data`, `C:\Users\op\AppData\Local\Google\Chrome\User Data`,
		`C:\Users\op\AppData\Local\Microsoft\Edge Beta\User Data`, `C:\Users\op\AppData\Local\Microsoft\Edge Dev\User Data`,
		`C:\Users\op\AppData\Local\Microsoft\Edge SxS\User Data`, `C:\Users\op\AppData\Local\Microsoft\Edge\User Data`,
		`C:\Users\op\AppData\Roaming\Mozilla\Firefox`,
	}
	sorted := func(lists ...[]string) []string {
		var all []string
		for _, l := range lists {
			all = append(all, l...)
		}
		slices.Sort(all)
		return all
	}

	for _, given := range [][3]string{
		{profile, profile + `\AppData\Roaming`, profile + `\AppData\Local`},
		{profile, "", ""},
		{`C:/Users/op/`, `C:/Users/op/AppData/Roaming`, `C:\Users\op\AppData\Local\`},
	} {
		got, err := windowsCredentialStorePaths(given[0], given[1], given[2], none, true)
		if err != nil {
			t.Fatal(err)
		}
		if want := sorted(plain, browser); !slices.Equal(got, want) {
			t.Errorf("given %q: the list is\n%s\nwant\n%s", given, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}

	chrome := func(k string) string {
		if k == "CHROME_USER_DATA_DIR" {
			return `D:\chrome-profile`
		}
		return ""
	}
	got, err := windowsCredentialStorePaths(profile, "", "", chrome, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, plain) {
		t.Errorf("WITH THE BROWSER GROUP DROPPED the list is\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(plain, "\n"))
	}
	if got, err = windowsCredentialStorePaths(profile, "", "", chrome, true); err != nil || !slices.Contains(got, `D:\chrome-profile`) {
		t.Errorf("with the browser group kept, CHROME_USER_DATA_DIR is not on the list (%v):\n%s", err, strings.Join(got, "\n"))
	}

	got, err = windowsCredentialStorePaths(profile, `D:\Roam`, `E:\Loc`, none, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range append(sorted(plain, browser), `D:\Roam\gcloud`, `D:\Roam\gnupg`, `D:\Roam\Mozilla\Firefox`, `E:\Loc\Google\Chrome\User Data`, `E:\Loc\Microsoft\Edge\User Data`) {
		if !slices.Contains(got, need) {
			t.Errorf("application data moved: %s is not on the list", need)
		}
	}

	values := map[string]string{}
	for i, key := range windowsCredentialOverrides {
		values[key] = `D:\moved\` + string(rune('a'+i))
	}
	got, err = windowsCredentialStorePaths(profile, "", "", func(k string) string { return values[k] }, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(windowsCredentialOverrides) != 7 {
		t.Errorf("the overrides are %v, want the seven the macOS and Linux list takes", windowsCredentialOverrides)
	}
	for key, value := range values {
		if !slices.Contains(got, value) {
			t.Errorf("%s=%s is not on the list", key, value)
		}
	}
	for _, p := range got {
		for _, owned := range []string{`\Microsoft\Credentials`, `\Microsoft\Protect`, `\Microsoft\Vault`} {
			if strings.Contains(p, owned) {
				t.Errorf("the list names a folder Windows owns: %s", p)
			}
		}
	}

	for _, bad := range []string{"", "relative", `C:`, `C:\`, `C:relative`, `\rooted`, `\\host`, `\\host\share`, `1:\x`} {
		if _, err := windowsCredentialStorePaths(bad, "", "", none, true); err == nil {
			t.Errorf("the profile %q was accepted", bad)
		}
		if bad == "" {
			continue
		}
		if _, err := windowsCredentialStorePaths(profile, bad, "", none, true); err == nil || !strings.Contains(err.Error(), "APPDATA") {
			t.Errorf("APPDATA=%q was accepted or not named: %v", bad, err)
		}
		if _, err := windowsCredentialStorePaths(profile, "", bad, none, true); err == nil || !strings.Contains(err.Error(), "LOCALAPPDATA") {
			t.Errorf("LOCALAPPDATA=%q was accepted or not named: %v", bad, err)
		}
		for _, key := range windowsCredentialOverrides {
			_, err := windowsCredentialStorePaths(profile, "", "", func(k string) string {
				if k == key {
					return bad
				}
				return ""
			}, true)
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q was accepted or not named: %v", key, bad, err)
			}
		}
	}
	if got, err := windowsCredentialStorePaths(`\\host\share\op`, "", "", none, false); err != nil || !slices.Contains(got, `\\host\share\op\.ssh`) {
		t.Errorf("a profile on a share must be listed (the wall then refuses what it cannot label): %v %v", got, err)
	}
}
