package dashboard

import (
	"strings"
	"testing"
)

func assertNoticeContainsExactLine(t *testing.T, label, notice, wantLine string) {
	t.Helper()
	for _, ln := range strings.Split(notice, "\n") {
		if ln == wantLine {
			return
		}
	}
	t.Fatalf("%s notice missing expected command\nwant line: %s\ngot:\n%s", label, wantLine, notice)
}

func TestLegacyRootReplaceNoticeQuotesShellArgByPlatform(t *testing.T) {
	winCases := []struct {
		name    string
		dir     string
		wantCmd string
	}{
		{
			name:    "straight_apostrophe",
			dir:     `C:\Users\my slot.v2\o'neal & $HOME %TEMP% (1)\tls`,
			wantCmd: `aii dashboard-replace-ca -tls-dir 'C:\Users\my slot.v2\o''neal & $HOME %TEMP% (1)\tls'`,
		},
		{
			name:    "typographic_left_and_right_single_quotes",
			dir:     "C:\\Users\\my slot.v2\\\u2018O\u2019Neal\u2019 & $HOME %TEMP% (1)\\tls",
			wantCmd: "aii dashboard-replace-ca -tls-dir 'C:\\Users\\my slot.v2\\\u2018\u2018O\u2019\u2019Neal\u2019\u2019 & $HOME %TEMP% (1)\\tls'",
		},
		{
			name:    "all_powershell_single_quote_delimiters",
			dir:     "C:\\Users\\o'neal \u2018a\u2019 \u201ab\u201b\\tls",
			wantCmd: "aii dashboard-replace-ca -tls-dir 'C:\\Users\\o''neal \u2018\u2018a\u2019\u2019 \u201a\u201ab\u201b\u201b\\tls'",
		},
	}
	for _, tc := range winCases {
		t.Run("windows_"+tc.name, func(t *testing.T) {
			winNotice := legacyRootReplaceNoticeForGOOS("studio.local", tc.dir, "windows")
			assertNoticeContainsExactLine(t, "Windows "+tc.name, winNotice, tc.wantCmd)
			if strings.Contains(winNotice, `'\''`) {
				t.Fatalf("Windows notice must not emit POSIX apostrophe escape:\n%s", winNotice)
			}
		})
	}

	unixCases := []struct {
		name    string
		dir     string
		wantCmd string
	}{
		{
			name:    "straight_apostrophe",
			dir:     `/tmp/my slot.v2/o'neal & $HOME (1)/tls`,
			wantCmd: `aii dashboard-replace-ca -tls-dir '/tmp/my slot.v2/o'\''neal & $HOME (1)/tls'`,
		},
		{
			name:    "typographic_single_quotes_literal",
			dir:     "/tmp/my slot.v2/\u2018O\u2019Neal\u2019 & o'neal (1)/tls",
			wantCmd: "aii dashboard-replace-ca -tls-dir '/tmp/my slot.v2/\u2018O\u2019Neal\u2019 & o'\\''neal (1)/tls'",
		},
	}
	for _, goos := range []string{"linux", "darwin"} {
		for _, tc := range unixCases {
			t.Run(goos+"_"+tc.name, func(t *testing.T) {
				unixNotice := legacyRootReplaceNoticeForGOOS("studio.local", tc.dir, goos)
				assertNoticeContainsExactLine(t, goos+" "+tc.name, unixNotice, tc.wantCmd)
			})
		}
	}
}
