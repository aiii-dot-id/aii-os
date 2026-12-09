package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"io"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/jsonschema"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

func runPlugin(args []string, stdout, stderr io.Writer) int {

	if len(args) < 1 {
		pluginUsage(stderr)
		return 2
	}
	switch args[0] {
	case "verify":
		return runPluginVerify(args[1:], stdout, stderr)
	case "catalog":
		return runPluginCatalog(args[1:], stdout, stderr)
	default:
		pluginUsage(stderr)
		return 2
	}
}

func pluginUsage(stderr io.Writer) {
	fmt.Fprintln(stderr, "usage: aii plugin <verify|catalog> ...")
	fmt.Fprintln(stderr, "  verify  [flags] <bundle.aiiospkg>                                verify a bundle offline against the pinned AIII trust roots")
	fmt.Fprintln(stderr, "  catalog -platform-key <root> -catalog-dir <dir> [search <q>]     browse the platform's signed plugin catalog")
}

func runPluginVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("aii plugin verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	certifierPath := fs.String("certifier-key", "", "pinned aiii plugin_publisher_certifier public key envelope (required to prove T1/T2)")
	reviewerPath := fs.String("reviewer-key", "", "pinned aiii plugin_reviewer public key envelope (required to prove T2)")
	platformPath := fs.String("platform-key", "", "pinned aiii platform_release public key envelope (required to prove T3)")
	trustDir := fs.String("trust-dir", "", "trust directory holding the signed revocation-status files (default: the status this program ships, for the roots it ships; a root named by path needs its own)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: aii plugin verify [flags] <bundle.aiiospkg>")
		return 2
	}

	var roots packagefmt.TrustRoots
	var err error
	if roots.PublisherCertifier, err = loadPinnedRoot(*certifierPath, packagefmt.KeyTypePublisherCertifier); err != nil {
		fmt.Fprintf(stderr, "certifier-key: %v\n", err)
		return 1
	}
	if roots.Reviewer, err = loadPinnedRoot(*reviewerPath, packagefmt.KeyTypeReviewer); err != nil {
		fmt.Fprintf(stderr, "reviewer-key: %v\n", err)
		return 1
	}
	if roots.PlatformReleaseList, roots.PlatformRelease, err = packagefmt.LoadPlatformReleaseTrust(*platformPath); err != nil {
		fmt.Fprintf(stderr, "platform-key: %v\n", err)
		return 1
	}
	if roots.PlatformRelease == nil && roots.PlatformReleaseList != nil {
		roots.PlatformRelease = roots.PlatformReleaseList.Current()
	}

	if *trustDir != "" {
		roots.Revocation = packagefmt.LoadRevocationStatus(*trustDir, roots, nil)
	} else {
		roots.Revocation = packagefmt.ShippedRevocationStatus(roots)
	}
	for _, line := range roots.Revocation.Describe() {
		fmt.Fprintln(stderr, line)
	}

	result, err := packagefmt.VerifyFile(fs.Arg(0), roots)
	if err != nil {
		fmt.Fprintf(stderr, "NOT VERIFIED: %v\n", err)
		var perr *packagefmt.Error
		if *trustDir == "" && errors.As(err, &perr) && perr.Reason == packagefmt.ReasonRevocationStatusUnavailable {
			fmt.Fprintln(stderr, "no -trust-dir was named: only the roots this program ships have their status with it; name the directory holding the status file of a root given by path")
		}
		return 1
	}

	if err := pluginhost.CheckPackageSchemas(fs.Arg(0), result, pluginhost.DefaultMaxInputSchemaBytes); err != nil {
		fmt.Fprintf(stderr, "NOT VERIFIED: %v\n", err)
		return 1
	}
	patternBytes, repeatExpansion, instructions := jsonschema.PatternBudgets()
	fmt.Fprintf(stderr, "schemas: checked against AII OS v%s (build %s). Limits: pattern %d bytes, repeat expansion %d, %d instructions, input schema %d bytes (the default).\n",
		app.VersionString(), app.BuildIdentity(), patternBytes, repeatExpansion, instructions, pluginhost.DefaultMaxInputSchemaBytes)
	fmt.Fprintf(stdout, "VERIFIED %s\n", result)
	return 0
}

func runPluginCatalog(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("aii plugin catalog", flag.ContinueOnError)
	fs.SetOutput(stderr)
	platformPath := fs.String("platform-key", "", "pinned aiii platform_release public key envelope (required: the catalog is platform_release-signed)")
	catalogDir := fs.String("catalog-dir", "", "local checkout of the plugin-catalog repository (holds "+plugincatalog.CatalogFileFor(plugincatalog.OwnLine())+" and its .sig)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *catalogDir == "" {
		fmt.Fprintln(stderr, "usage: aii plugin catalog -platform-key <root> -catalog-dir <dir> [search <query>]")
		return 2
	}
	list, root, err := packagefmt.LoadPlatformReleaseTrust(*platformPath)
	if err != nil {
		fmt.Fprintf(stderr, "platform-key: %v\n", err)
		return 1
	}
	var cat *plugincatalog.Index
	if list != nil {
		cat, err = plugincatalog.LoadCatalogForLineWithList(*catalogDir, list, plugincatalog.OwnLine(), time.Now())
	} else {
		cat, err = plugincatalog.LoadCatalog(*catalogDir, root)
	}
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	query := ""
	if fs.NArg() >= 2 && fs.Arg(0) == "search" {
		query = fs.Arg(1)
	}
	entries := cat.Search(query)
	fmt.Fprintf(stdout, "AII OS plugin catalog v%d (%s) — %d plugin(s)\n", cat.Version, cat.Generated, len(entries))
	for _, e := range entries {
		here := "no build for this host"
		if _, pkg, serr := cat.Select(e.ID); serr == nil && pkg != nil {
			here = fmt.Sprintf("%s/%s %s", pkg.Platform, pkg.Arch, pkg.SHA256)
		}
		fmt.Fprintf(stdout, "  %s %s [%s] — %s\n    %s\n", e.ID, e.Version, e.Tier, e.Summary, here)
	}
	return 0
}

func loadPinnedRoot(path, keyType string) (*sigenvelope.PublicKeyEnvelope, error) {
	return packagefmt.PinnedOrShipped(path, keyType)
}
