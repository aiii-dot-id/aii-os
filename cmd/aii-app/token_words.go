//go:build (darwin && !ios) || (linux && !android) || windows

package main

import (
	"net/url"
	"os/exec"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/consolewin"
)

func signInURL(aii, dir, plain string) (string, bool) {
	u, err := url.Parse(plain)
	if err != nil || u.Port() == "" {
		return plain, false
	}
	cmd := exec.Command(aii, "dashboard-link", "-dir", dir, "-port", u.Port())
	consolewin.Hide(cmd)
	out, err := cmd.Output()
	got := strings.TrimSpace(string(out))
	if err != nil || (got != plain && !strings.HasPrefix(got, plain+"/auth/link#")) {
		return plain, false
	}
	return got, true
}

func signedInOpener(aii, dir string, open func(string) error, linked *bool) func(string) error {
	return func(plain string) error {
		target, ok := signInURL(aii, dir, plain)
		*linked = ok
		return open(target)
	}
}

func linkCommand(aii, dir string) string {
	line, _ := launcherShell.Command(aii, "dashboard-link", "-dir", dir)
	return line
}

func tokenCommand(aii, dir string) string {
	line, _ := launcherShell.Command(aii, "dashboard-token", "-dir", dir)
	return line
}

func firstStartTokenNote(aii, dir string) string {
	where := terminalName
	if launcherShell.Name() != terminalName {
		where += " (" + launcherShell.Name() + ")"
	}
	return "AII OS could not sign this browser in automatically. The sign-in page shows an Access code box once in each browser; after that, the browser stays signed in.\n\n" +
		"To print a one-time sign-in link for this slot (valid for two minutes by default), run this in " + where + ":\n\n" +
		linkCommand(aii, dir) + "\n\n" +
		"and open the link it prints. Or to print the access token and paste it into the Access code box, run:\n\n" +
		tokenCommand(aii, dir) + "\n\n" +
		"and paste what it prints into the Access code box."
}
