//go:build unix && !scopedecideseams

package main

func seamOn(string) bool               { return false }
func seamValue(string) string          { return "" }
func seamLookup(string) (string, bool) { return "", false }
func seamLog(string)                   {}
func plantSwap(int, string, string)    {}
