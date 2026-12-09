//go:build windows

package install

import (
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// THE MACHINE SERVICE IS STARTED BY THE ACCOUNT'S TASK, with the settings
// it was registered with, in the person's session. Opt-in
// (AII_WINDOWS_TASK_LIVE=1): it registers a task of its own name for a
// script that leaves a marker, runs it as an identity host would, reads
// the registered settings back, and deletes it. Run it in the desktop's
// session: from session 0 (ssh) the start is refused, which the second
// half shows instead.
func TestTheAccountsTaskStartsTheServiceWithItsSettings(t *testing.T) {
	if err := machineStartAllowed(); err != nil {
		t.Logf("this process may not start the service: %v", err)
		if !strings.Contains(err.Error(), "session 0") && !strings.Contains(err.Error(), "elevated") {
			t.Fatalf("the refusal must name the session or the token: %v", err)
		}
		return
	}
	if os.Getenv("AII_WINDOWS_TASK_LIVE") != "1" {
		t.Skip("set AII_WINDOWS_TASK_LIVE=1 to register and run a throwaway task")
	}
	// The one test that asks the real task scheduler, for a task of its
	// own name: past TestMain's refusing schtasks.
	t.Setenv("PATH", realPATH)
	dir := t.TempDir()
	marker := filepath.Join(dir, "started.txt")
	script := filepath.Join(dir, "start.cmd")
	if err := os.WriteFile(script, []byte("@echo started> \""+marker+"\"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := "AII OS machine test " + tu.User.Sid.String()
	xml := filepath.Join(dir, "task.xml")
	if err := os.WriteFile(xml, utf16LE(machineTaskXML(tu.User.Sid.String(), script, "", dir)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := schtasks("/Create", "/F", "/TN", name, "/XML", xml); err != nil {
		t.Fatalf("register: %v: %s", err, out)
	}
	t.Cleanup(func() { schtasks("/Delete", "/F", "/TN", name) })
	if out, err := schtasks("/Run", "/TN", name); err != nil {
		t.Fatalf("run: %v: %s", err, out)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the task did not run its action")
		}
		time.Sleep(200 * time.Millisecond)
	}
	out, err := schtasks("/Query", "/XML", "/TN", name)
	if err != nil {
		t.Fatalf("query: %v: %s", err, out)
	}
	for _, want := range []string{"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>", "<Priority>5</Priority>", "<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>", "<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>", "<LogonType>InteractiveToken</LogonType>"} {
		if !strings.Contains(out, want) {
			t.Errorf("the registered task lacks %s:\n%s", want, out)
		}
	}

	if strings.Contains(out, "<RunLevel>HighestAvailable</RunLevel>") {
		t.Errorf("the registered task runs elevated:\n%s", out)
	}
}

// THE ACCOUNT'S TASK IS REMOVED, AND CONFIRMED GONE, BY THE REAL SCHEDULER
// . Opt-in (AII_WINDOWS_TASK_LIVE=1), in the desktop's
// session, on an account that has no machine task of its own: it registers
// one under the account's real name, never over another, reads back that
// the task there runs its own script, removes it with deleteMachineTask,
// which confirms the removal from a list of tasks it read, checks that
// list no longer names it, and removes it a second time, which changes
// nothing. An account that already has its task is not touched.
func TestTheAccountsTaskIsRemovedAndConfirmedGoneByTheRealScheduler(t *testing.T) {
	if err := machineStartAllowed(); err != nil {
		t.Skipf("this process may not start the service: %v", err)
	}
	if os.Getenv("AII_WINDOWS_TASK_LIVE") != "1" {
		t.Skip("set AII_WINDOWS_TASK_LIVE=1 to register and remove the account's machine task")
	}
	t.Setenv("PATH", realPATH)
	name, err := machineTaskName()
	if err != nil {
		t.Fatal(err)
	}
	// A list that does not read fails here, before anything changes: a
	// broken query must not pass for "no task" and drop the control
	//.
	listed, err := taskListed(name)
	if err != nil {
		t.Fatalf("the scheduler's list did not read before the test changed anything: %v", err)
	}
	if listed {
		t.Skip("this account already has its machine task; nothing is touched")
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "start.cmd")
	if err := os.WriteFile(script, []byte("@exit /b 0\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	xml := filepath.Join(dir, "task.xml")
	if err := os.WriteFile(xml, utf16LE(machineTaskXML(tu.User.Sid.String(), script, "", dir)), 0o600); err != nil {
		t.Fatal(err)
	}
	// Never over another registration: no /F,
	// so a task that appeared since the list was read is refused, not
	// replaced, and only a task this test made is ever removed.
	if out, err := schtasks("/Create", "/TN", name, "/XML", xml); err != nil {
		t.Fatalf("register (refused rather than replacing a task by this name): %v: %s", err, out)
	}
	// The task at that name is this test's: its action is the test's own
	// script. Only then is it removed, here or by the cleanup.
	if cmd, err := taskCommand(name); err != nil || cmd != script {
		t.Fatalf("the task at %q is not the one this test registered (its command %q, %v); it is left alone", name, cmd, err)
	}
	t.Cleanup(func() {
		if listed, _ := taskListed(name); !listed {
			return
		}
		if cmd, err := taskCommand(name); err == nil && cmd == script {
			schtasks("/Delete", "/F", "/TN", name)
		}
	})
	if listed, err := taskListed(name); err != nil || !listed {
		t.Fatalf("the registered task is not on the scheduler's list (%v): %v", listed, err)
	}
	if err := deleteMachineTask(); err != nil {
		t.Fatalf("the removal was not confirmed: %v", err)
	}
	if listed, err := taskListed(name); err != nil || listed {
		t.Fatalf("after its confirmed removal the list still names it (%v), or did not read: %v", listed, err)
	}
	if err := deleteMachineTask(); err != nil {
		t.Fatalf("a second removal of a task that is gone: %v", err)
	}
}

// taskCommand is the registered task's one action's command, read from the
// scheduler's XML for it: the decoded Actions/Exec/Command, compared whole,
// of a task whose only action is that Exec.
func taskCommand(name string) (string, error) {
	out, err := schtasks("/Query", "/XML", "/TN", name)
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, out)
	}
	var task struct {
		Actions struct {
			Any []struct {
				XMLName xml.Name
				Command string `xml:"Command"`
			} `xml:",any"`
		} `xml:"Actions"`
	}
	d := xml.NewDecoder(strings.NewReader(out))
	// The text is already decoded; its declaration still says UTF-16.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	if err := d.Decode(&task); err != nil {
		return "", err
	}
	// Every action, of any kind, is counted: one Exec and nothing beside it.
	if a := task.Actions.Any; len(a) != 1 || a[0].XMLName.Local != "Exec" {
		return "", fmt.Errorf("the task's actions are not one Exec: %d action(s)", len(a))
	}
	return task.Actions.Any[0].Command, nil
}
