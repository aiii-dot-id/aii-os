//go:build !linux || android

package main

func checkSlotShell(string) error { return nil }
