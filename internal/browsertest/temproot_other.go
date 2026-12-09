//go:build !unix || android || ios

package browsertest

import "os"

func chromeTempRoot() string { return os.TempDir() }
