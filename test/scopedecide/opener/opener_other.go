//go:build !unix

package opener

import "runtime"

type fileID struct{}

func sameID(a, b fileID) bool { return false }

func readOnce(path string, limit int) ([]byte, fileID, error) {
	return nil, fileID{}, refuse(path, "the opener reads on unix only, and this is "+runtime.GOOS, nil)
}
