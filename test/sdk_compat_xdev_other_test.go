//go:build !unix

package test

func statDevice(string) (uint64, bool) {
	return 0, false
}
