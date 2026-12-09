package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: aii-release payload|verify|signer-cert-payload|bundle-release-sig|assets|programs|archive-files|complete|licenses|capabilities|status-payload|catalog-payload|catalog-verify|ledger-shapes|ring5-floor [flags]")
		return 2
	}
	switch args[0] {
	case "payload":
		return runPayload(args[1:], stdout, stderr)
	case "verify":
		return runVerify(args[1:], stdout, stderr)
	case "signer-cert-payload":
		return runSignerCertPayload(args[1:], stdout, stderr)
	case "bundle-release-sig":
		return runBundleReleaseSig(args[1:], stdout, stderr)
	case "assets":
		return runAssets(args[1:], stdout, stderr)
	case "programs":
		return runPrograms(args[1:], stdout, stderr)
	case "archive-files":
		return runArchiveFiles(args[1:], stdout, stderr)
	case "complete":
		return runComplete(args[1:], stdout, stderr)
	case "licenses":
		return runLicenses(args[1:], stdout, stderr)
	case "capabilities":
		return runCapabilities(args[1:], stdout, stderr)
	case "status-payload":
		return runStatusPayload(args[1:], stdout, stderr)
	case "catalog-payload":
		return runCatalogPayload(args[1:], stdout, stderr)
	case "catalog-verify":
		return runCatalogVerify(args[1:], stdout, stderr)
	case "ledger-shapes":
		return ledgerShapes(args[1:], stdout, stderr, besideLedger)
	case "ring5-floor":
		return runRing5Floor(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "aii-release: unknown verb %q (payload, verify, signer-cert-payload, bundle-release-sig, assets, programs, archive-files, complete, licenses, capabilities, status-payload, catalog-payload, catalog-verify, ledger-shapes, ring5-floor)\n", args[0])
		return 2
	}
}

func runPayload(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("payload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	artifact := fs.String("artifact", "", "the release archive to sign, or the evidence tarball (required)")
	version := fs.String("version", "", "release version (required)")
	platform := fs.String("platform", "", "target platform (required)")
	arch := fs.String("arch", "", "target arch (required)")
	sourceRev := fs.String("source-rev", "", "the commit this artifact was built from (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *artifact == "" || *version == "" || *platform == "" || *arch == "" || *sourceRev == "" {
		fs.Usage()
		return 2
	}
	data, err := os.ReadFile(*artifact)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	out, err := updates.MarshalPayload(updates.ReleasePayload{
		ArchiveHash: updates.ArchiveHash(data),
		Version:     *version,
		Platform:    *platform,
		Arch:        *arch,
		SourceRev:   *sourceRev,
	})
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(out))
	return 0
}

func runVerify(args []string, stdout, stderr *os.File) int {
	return runVerifyWithClock(args, stdout, stderr, time.Now, nil)
}

func runVerifyWithClock(args []string, stdout, stderr *os.File, now func() time.Time, shippedList *rootlist.List) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	kind := fs.String("kind", "release", "release (an update archive) or evidence (a sealed bundle)")
	artifact := fs.String("artifact", "", "the release archive (required)")
	sig := fs.String("sig", "", "its detached .release.sig or .platform.sig (required)")
	rootPath := fs.String("root", "", "pinned platform_release root envelope (default: the shipped root list)")
	trustDir := fs.String("trust-dir", "", "revocation snapshot directory (default: the shipped snapshot directly)")
	atFlag := fs.String("at", "", "RFC3339 instant to judge certificate chain validity (default: current time)")
	version := fs.String("version", "", "expected version (required)")
	platform := fs.String("platform", "", "expected platform (required)")
	arch := fs.String("arch", "", "expected arch (required)")
	sourceRev := fs.String("source-rev", "", "expected source revision (optional but recommended)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *artifact == "" || *sig == "" || *version == "" || *platform == "" || *arch == "" {
		fs.Usage()
		return 2
	}
	statusAt := now().UTC()
	certAt := statusAt
	if *atFlag != "" {
		parsed, err := time.Parse(time.RFC3339, *atFlag)
		if err != nil {
			fmt.Fprintf(stderr, "aii-release: -at must be RFC3339: %v\n", err)
			return 2
		}
		certAt = parsed.UTC()
	}
	archiveBytes, err := os.ReadFile(*artifact)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	sigBytes, err := os.ReadFile(*sig)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	var (
		list   *rootlist.List
		pinned *sigenvelope.PublicKeyEnvelope
	)
	if *rootPath != "" {
		pinned, err = packagefmt.LoadPinnedRootShape(*rootPath)
		if err != nil {
			fmt.Fprintf(stderr, "aii-release: platform root: %v\n", err)
			return 1
		}
	} else {
		list = shippedList
		if list == nil {
			list = packagefmt.ShippedPlatformReleaseRoots()
		}
	}
	want := updates.ReleasePayload{Version: *version, Platform: *platform, Arch: *arch, SourceRev: *sourceRev}
	var (
		res  updates.VerifyResult
		verr error
	)
	switch *kind {
	case "release":
		res, verr = updates.VerifyRelease(sigBytes, archiveBytes, list, pinned, *trustDir, want, certAt, statusAt)
	case "evidence":
		res, verr = updates.VerifyEvidence(sigBytes, archiveBytes, list, pinned, *trustDir, want, certAt, statusAt)
	default:
		fmt.Fprintf(stderr, "aii-release: -kind must be release or evidence, not %q\n", *kind)
		return 2
	}
	if verr != nil {
		fmt.Fprintf(stderr, "NOT VERIFIED: %v\n", verr)
		return 1
	}
	fmt.Fprintf(
		stdout,
		"VERIFIED %s %s %s/%s cert_at=%s status_source=%s status_signer=%s trust_epoch=%d status_issue_date=\"issue date unavailable in v1\"\n",
		*kind, *version, *platform, *arch,
		certAt.Format(time.RFC3339), res.StatusSource, res.StatusSignerKey, res.StatusTrustEpoch,
	)
	return 0
}

func runSignerCertPayload(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("signer-cert-payload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	signerPath := fs.String("signer", "", "release_signer public key envelope JSON (required)")
	notBefore := fs.String("not-before", "", "certificate not_before RFC3339 timestamp (required)")
	notAfter := fs.String("not-after", "", "certificate not_after RFC3339 timestamp (required)")
	purposesCSV := fs.String("purposes", "", "comma-separated purposes from {release,release.evidence_bundle,plugin.catalog,plugin.platform_release} (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *signerPath == "" || *notBefore == "" || *notAfter == "" || *purposesCSV == "" {
		fs.Usage()
		return 2
	}
	signerRaw, err := os.ReadFile(*signerPath)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	var purposes []string
	for _, p := range strings.Split(*purposesCSV, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			purposes = append(purposes, p)
		}
	}
	out, err := updates.MarshalSignerCertPayload(signerRaw, *notBefore, *notAfter, purposes)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(out))
	return 0
}

func runBundleReleaseSig(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("bundle-release-sig", flag.ContinueOnError)
	fs.SetOutput(stderr)
	certPath := fs.String("cert", "", "signed release.signer_certificate envelope (required)")
	sigPath := fs.String("sig", "", "signed artifact signature envelope (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *certPath == "" || *sigPath == "" {
		fs.Usage()
		return 2
	}
	certBytes, err := os.ReadFile(*certPath)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	sigBytes, err := os.ReadFile(*sigPath)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	out, err := updates.MarshalReleaseSigBundle(certBytes, sigBytes)
	if err != nil {
		fmt.Fprintf(stderr, "aii-release: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(out))
	return 0
}

func runAssets(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("assets", flag.ContinueOnError)
	fs.SetOutput(stderr)
	version := fs.String("version", "", "release version (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *version == "" {
		fs.Usage()
		return 2
	}
	row := func(name string, t updates.Target) {
		fmt.Fprintln(stdout, name, t.Platform, t.Arch, packagefmt.GOOSFor(t.Platform))
	}
	for _, t := range updates.SupportedTargets() {
		row(updates.AssetName(*version, t.Platform, t.Arch), t)
	}

	for _, t := range updates.BundleTargets() {
		row(updates.BundleAssetName(*version, t.Platform, t.Arch), t)
	}

	for _, t := range updates.PackageTargets() {
		row(updates.PackageAssetName(*version, t.Arch), t)
	}
	return 0
}
