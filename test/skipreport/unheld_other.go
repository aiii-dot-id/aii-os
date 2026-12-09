//go:build !unix

package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
)

func readUnheldOffUnix(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return os.ReadFile(path)
}

func readLogs(ref, run string) ([]string, error) {
	path, sum, err := splitRef(ref)
	if err != nil {
		return nil, err
	}
	raw, err := readUnheldOffUnix(path)
	if err != nil {
		return nil, err
	}
	if got := digestOf(raw); got != sum {
		return nil, fmt.Errorf("%s: its digest is %s, not %s", path, got, sum)
	}
	names, err := parseLogs(raw, run)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return names, nil
}

func readLogEntry(name string) ([]byte, string, error) {
	sum, path, err := entry(name)
	if err != nil {
		return nil, name, err
	}
	raw, err := readUnheldOffUnix(path)
	if err != nil {
		return nil, path, err
	}
	if digestOf(raw) != sum {
		return nil, path, errors.New("the log is not what its job left (its digest differs from the list's)")
	}
	return raw, path, nil
}

func readCritical(path string) ([]critical, error) {
	raw, err := readUnheldOffUnix(path)
	if err != nil {
		return nil, err
	}
	return parseCritical(raw, path)
}

func offUnix(what string) error {
	return fmt.Errorf("%s is read on unix only, and this is %s", what, runtime.GOOS)
}

func readLogRef(ref string) ([]byte, string, error) {
	return nil, ref, offUnix("a log given by its ref")
}

func readElsewhere(ref, run string) (map[test]bool, error) {
	return nil, offUnix("the manifest of the tests given elsewhere (-elsewhere)")
}

func readAnswered(ref string, source *string) (map[test]bool, error) {
	return nil, offUnix("the unprivileged record (-answered)")
}
