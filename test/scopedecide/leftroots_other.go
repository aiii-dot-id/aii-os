//go:build unix && !linux

package main

import "errors"

func tmpdirFilesystem(int) (uint64, uint64, error) {
	return 0, 0, errors.New("this runner keeps no list of local filesystems on this system")
}

func readBootID() (string, string) {
	return "", "the boot id could not be read: this system has no procfs"
}
