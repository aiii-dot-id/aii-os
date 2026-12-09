//go:build !windows && !(linux && !android) && !(darwin && !ios)

package pluginhost

import (
	"fmt"
	"runtime"
)

func freeDiskAt(string) (free, total int64, err error) {
	return 0, 0, fmt.Errorf("free disk is not measured on %s", runtime.GOOS)
}
