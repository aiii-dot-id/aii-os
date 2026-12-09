//go:build linux && !android

package machine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

const Supported = true

func LinkPath(dir string) (string, error) {
	rt, err := linkRuntimeDirCarried(os.Getenv("XDG_RUNTIME_DIR"), install.RuntimeDirResolved)
	if err != nil {
		return "", err
	}
	name := "aii-machine"
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	if def, err := install.MachineDir(); err != nil || filepath.Clean(def) != filepath.Clean(abs) {
		sum := sha256.Sum256([]byte(filepath.Clean(abs)))
		name += "-" + hex.EncodeToString(sum[:6])
	}
	return filepath.Join(rt, name, linkFileName), nil
}

func prepareLinkDir(path string) error {
	return ensureOwnerOnlyDir(filepath.Dir(path))
}
