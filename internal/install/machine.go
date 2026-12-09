package install

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

const MachineDirName = "machine"

func MachineDir() (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, MachineDirName), nil
}

func RegisteredMachineImage() (string, error) {
	return registeredMachineImage(MachineRegistration)
}

func registeredMachineImage(read func() (string, bool, error)) (string, error) {
	program, registered, err := read()
	if err != nil {
		return "", fmt.Errorf("read the machine service's registration: %w", err)
	}
	if !registered {
		return "", nil
	}
	if strings.TrimSpace(program) == "" {
		return "", errors.New("the machine service's registration names no program")
	}
	return program, nil
}

type StartupSlot struct {
	Slot string
	Dir  string
}

func startupApprovedDisabled(b []byte) bool {
	return len(b) > 0 && b[0]&1 == 1
}
