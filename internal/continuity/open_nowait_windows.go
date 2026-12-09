//go:build windows

package continuity

import (
	"os"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func openNoWait(path string) (*os.File, error) { return atomicfile.Open(path) }
