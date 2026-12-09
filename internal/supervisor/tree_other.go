//go:build (!darwin && !linux) || ios || android

package supervisor

import (
	"errors"
	"os"
	"os/exec"
)

type procTree struct{}

func treeKeeperArgv() []string { return nil }

func startTree(cmd, keeper *exec.Cmd) (*procTree, error) { return nil, nil }

func (t *procTree) note(root int) {}

func (t *procTree) retire() error { return nil }

func statusTree(status *os.File) (*procTree, error) {
	return nil, errors.New("no sandbox status record on this platform")
}

func (t *procTree) started(outer int) {}

func (t *procTree) abandoned() {}

func (t *procTree) holds() bool { return false }
