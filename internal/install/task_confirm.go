package install

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"
)

func confirmTaskRemoved(name, deleteOut string, deleteErr error, list func() (string, error)) error {
	listed, err := taskListedIn(name, list)
	switch {
	case err != nil:
		return fmt.Errorf("the machine service's task %s: its removal is not confirmed (its delete: %v %s): %w", name, deleteErr, deleteOut, err)
	case listed && deleteErr != nil:
		return fmt.Errorf("the machine service's task %s is still registered: its delete failed: %v: %s", name, deleteErr, deleteOut)
	case listed:
		return fmt.Errorf("the machine service's task %s is still registered after its delete", name)
	}
	return nil
}

func taskListedIn(name string, list func() (string, error)) (bool, error) {
	out, err := list()
	if err != nil {
		return false, fmt.Errorf("the scheduler's list of tasks could not be read: %v: %s", err, out)
	}
	r := csv.NewReader(strings.NewReader(out))
	r.FieldsPerRecord = 3
	for {
		fields, err := r.Read()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("the scheduler's list of tasks does not read, so it cannot show the task gone: %w", err)
		}
		if strings.EqualFold(strings.TrimPrefix(fields[0], `\`), name) {
			return true, nil
		}
	}
}
