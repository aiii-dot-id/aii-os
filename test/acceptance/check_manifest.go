//go:build acceptance

package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
)

// readManifest checks authored data without opening a slot, starting a
// provider, or printing the inputs and the judge's expected answers.
func readManifest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check-manifest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("manifest", "", "frozen v2 manifest")
	set := fs.String("set", "", "expected development or heldout set")
	if err := fs.Parse(args); err != nil {
		return exitRefused
	}
	if *path == "" || (*set != acceptance.Development && *set != acceptance.Heldout) || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "check-manifest requires -manifest and -set (development or heldout)")
		return exitRefused
	}
	raw, err := os.ReadFile(*path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	m, err := acceptance.ParseOwnedManifest(raw)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", *path, err)
		return exitRefused
	}
	if m.Set != *set {
		fmt.Fprintf(stderr, "manifest is for %s, requested %s\n", m.Set, *set)
		return exitRefused
	}
	variants := 0
	for _, j := range m.Jobs {
		variants += len(j.Variants)
	}
	if _, err := fmt.Fprintf(stdout, "version=%d set=%s jobs=%d variants=%d negative_cases=%d sha256=%s\n", m.Version, m.Set, len(m.Jobs), variants, len(m.NegativeCases), m.SHA256); err != nil {
		return exitFail
	}
	return exitPass
}
