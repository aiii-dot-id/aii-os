package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/aiii-dot-id/aii-os/internal/privterms"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("privterms", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		repo         string
		commit       string
		role         string
		side         string
		manifestPath string
		termsPath    string
		profile      string
		minFiles     int
		printChecked bool
	)
	fs.StringVar(&repo, "repo", "", "path to target Git repository (required)")
	fs.StringVar(&commit, "commit", "", "Git revision resolved once to a commit OID (required)")
	fs.StringVar(&role, "role", "", "registered repository role from sources.json manifest, or reserved \"tools\" (required)")
	fs.StringVar(&side, "side", "", "repository side under -role: private or public (required)")
	fs.StringVar(&manifestPath, "manifest", "", "path to sources.json repository manifest (required)")
	fs.StringVar(&termsPath, "terms", "", "path to private terms file (required; falls back to AII_PRIVATE_TERMS only if set)")
	fs.StringVar(&profile, "profile", "", "scan profile: host or public (required)")
	fs.IntVar(&minFiles, "min-files", 0, "minimum positive scanned entries floor (defaults to 1000 for host, 1 for public)")
	fs.BoolVar(&printChecked, "print-checked", false, "print sorted list of scanned paths")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "privterms: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if termsPath == "" {
		termsPath = os.Getenv("AII_PRIVATE_TERMS")
	}
	if repo == "" || commit == "" || role == "" || side == "" || manifestPath == "" || termsPath == "" || profile == "" {
		fmt.Fprintln(stderr, "privterms: -repo, -commit, -role, -side, -manifest, -terms (or AII_PRIVATE_TERMS), and -profile are required")
		return 2
	}

	minSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "min-files" {
			minSet = true
		}
	})
	if !minSet {
		def, err := privterms.DefaultMinFiles(profile)
		if err != nil {
			fmt.Fprintf(stderr, "privterms: %v\n", err)
			return 2
		}
		minFiles = def
	} else if minFiles <= 0 {
		fmt.Fprintf(stderr, "privterms: -min-files must be positive, got %d\n", minFiles)
		return 2
	}

	manifest, err := privterms.LoadManifest(manifestPath)
	if err != nil {
		fmt.Fprintf(stderr, "privterms: manifest: %v\n", err)
		return 1
	}

	terms, err := privterms.ParseFile(termsPath)
	if err != nil {
		fmt.Fprintf(stderr, "privterms: terms: %v\n", err)
		return 1
	}

	rep, err := privterms.ScanCommit(repo, commit, role, side, profile, manifest, minFiles, terms)
	if rep != nil {
		_, _ = io.WriteString(stdout, rep.FormatSummary())
		if printChecked {
			for _, p := range rep.CheckedPaths {
				fmt.Fprintf(stdout, "checked=%s\n", p)
			}
		}
		for _, f := range rep.Findings {
			fmt.Fprintln(stdout, f)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "privterms: %v\n", err)
		return 1
	}
	if len(rep.Findings) > 0 {
		fmt.Fprintf(stderr, "privterms: REFUSED (%d finding(s))\n", len(rep.Findings))
		return 1
	}
	fmt.Fprintln(stdout, "verdict=PASS")
	return 0
}
