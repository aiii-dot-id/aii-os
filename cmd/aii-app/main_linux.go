//go:build linux && !android

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

func openURL(url string) error { return exec.Command("xdg-open", url).Run() }

func alert(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	_ = exec.Command("notify-send", "--app-name=AII OS", "AII OS could not start", msg).Run()
}

const terminalName = "a terminal"

func tell(title, msg string) {
	fmt.Fprintln(os.Stderr, title+": "+msg)
	_ = exec.Command("notify-send", "--app-name=AII OS", title, msg).Run()
}

func tellStarted(title, msg string) {
	fmt.Fprintln(os.Stderr, title+": "+msg)
	_ = exec.Command("notify-send", "--app-name=AII OS", title, msg).Start()
}

func ask(question, yes, no string) (answer, asked bool) {
	var cmd *exec.Cmd
	if zenity, err := exec.LookPath("zenity"); err == nil {
		cmd = exec.Command(zenity, "--question", "--no-markup", "--title=AII OS", "--text="+question, "--ok-label="+yes, "--cancel-label="+no)
	} else if kdialog, err := exec.LookPath("kdialog"); err == nil {
		cmd = exec.Command(kdialog, "--title", "AII OS", "--yes-label", yes, "--no-label", no, "--yesno", question)
	} else {
		return false, false
	}
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, true
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, true
	}
	return false, false
}

func uninstallFromApp(string) error {
	return errors.New("on Linux, uninstall with: aii uninstall (and remove the package: sudo apt remove aii-os)")
}
