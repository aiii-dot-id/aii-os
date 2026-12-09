//go:build !windows

package fileperm

func closeRetained(string) (bool, error) { return false, nil }

func retainedClosed(string) (bool, error) { return true, nil }

func holdRetainedRoots(string, string) (func(), error) { return func() {}, nil }
