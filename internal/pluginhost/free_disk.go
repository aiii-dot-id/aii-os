package pluginhost

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type DiskFloor struct {
	Percent  int   `json:"percent,omitempty"`
	CapBytes int64 `json:"cap_bytes,omitempty"`
}

const (
	DefaultDiskFloorPercent  = 15
	DefaultDiskFloorCapBytes = int64(2 << 30)
)

func (f DiskFloor) Of(total int64) int64 {
	pct, capBytes := int64(f.Percent), f.CapBytes
	if pct <= 0 {
		pct = DefaultDiskFloorPercent
	}
	if capBytes <= 0 {
		capBytes = DefaultDiskFloorCapBytes
	}
	if total <= 0 {
		return capBytes
	}
	share := total/100*pct + total%100*pct/100
	return min(share, capBytes)
}

func freeDisk(dir string) (free, total int64, err error) {
	p := filepath.Clean(dir)
	for {
		_, err := os.Stat(p)
		if err == nil {
			return freeDiskAt(p)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return 0, 0, err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return 0, 0, fmt.Errorf("no part of %s exists", dir)
		}
		p = parent
	}
}
