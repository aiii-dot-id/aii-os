//go:build unix && !handoverseams

package main

func seamLog(string)                {}
func seamRecord(string) error       { return nil }
func seamOn(string) bool            { return false }
func seamValue(string) string       { return "" }
func seamEnv() []string             { return nil }
func seamNames() []string           { return nil }
func plantEntry(int, string)        {}
func plantInHome(int)               {}
func plantSwap(int, string, string) {}
