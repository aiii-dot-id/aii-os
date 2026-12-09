//go:build !darwin && !ios

package store

func probeFullSync(string) error { return nil }
