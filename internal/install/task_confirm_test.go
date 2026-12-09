package install

import (
	"errors"
	"strings"
	"testing"
)

// A TASK'S REMOVAL IS CONFIRMED ONLY BY A LIST THAT WAS READ, on
// every system: the three cases the lead named, and a listing that names
// the task under another case or beside others.
func TestATasksRemovalIsConfirmedOnlyByAListThatWasRead(t *testing.T) {
	const name = `AII OS machine S-1-5-21-1-2-3-1001`
	listing := func(out string, err error) func() (string, error) {
		return func() (string, error) { return out, err }
	}
	other := "\"\\Microsoft\\Windows\\Defrag\\ScheduledDefrag\",\"N/A\",\"Ready\"\r\n"
	held := other + "\"\\" + name + "\",\"N/A\",\"Ready\"\r\n"
	for _, c := range []struct {
		what      string
		deleteErr error
		list      func() (string, error)
		want      string // "" for confirmed gone
		listErr   bool   // the list itself cannot be read: MachineGone's read is an error too
	}{
		{"the delete answered and the list omits the task", nil, listing(other, nil), "", false},
		{"the delete answered and the list could not be read", nil, listing("ERROR: Access is denied.", errors.New("exit status 1")), "its removal is not confirmed", true},
		{"the list still holds the task", nil, listing(held, nil), "still registered after its delete", false},
		{"the delete failed and the list still holds it", errors.New("exit status 1"), listing(held, nil), "its delete failed", false},
		{"the delete failed because there was no task, and the list omits it", errors.New("exit status 1"), listing(other, nil), "", false},
		{"the list names it in another case", nil, listing(strings.ToUpper(held), nil), "still registered", false},
		// a list that exits 0 with the task's row cut inside
		// a quoted field does not show it gone.
		{"a list that exits 0 with a row cut inside its quotes", nil, listing(other+"\"\\AII OS machine S-1-5-21-1-2", nil), "does not read", true},
		// a row that is not three columns is a list of another
		// shape, not one that was read, whether short or long.
		{"a list with a short row, omitting the task", nil, listing(other+"\"\\Another task\",\"Ready\"\r\n", nil), "does not read", true},
		{"a list with a long row, omitting the task", nil, listing(other+"\"\\Another task\",\"N/A\",\"Ready\",\"x\"\r\n", nil), "does not read", true},
		// The positive control beside it: a list that reads, omitting the task.
		{"a list that reads, with blank lines, omitting the task", nil, listing("\r\n"+other+"\r\n", nil), "", false},
	} {
		// MachineGone reads the same list through taskListedIn: an error
		// there for every case deleteMachineTask cannot confirm by reading.
		if _, lerr := taskListedIn(name, c.list); (lerr != nil) != c.listErr {
			t.Errorf("%s: MachineGone's read of the list: %v, want an error %v", c.what, lerr, c.listErr)
		}
		err := confirmTaskRemoved(name, "", c.deleteErr, c.list)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v, want confirmed gone", c.what, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want an error saying %q", c.what, err, c.want)
		}
	}
}
