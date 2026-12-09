//go:build !windows

package pluginhost

func renameRefusedBySharingViolation(error) bool { return false }
