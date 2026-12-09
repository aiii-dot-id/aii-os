package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func runDashboardReplaceCA(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dashboard-replace-ca", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Identity install directory")
	config := fs.String("config", "", "Path to config file (default: config/config.json)")
	tlsDir := fs.String("tls-dir", "", "Path to dashboard TLS directory (exclusive with -dir and -config)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "dashboard-replace-ca: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *tlsDir != "" && (*dir != "" || *config != "") {
		fmt.Fprintln(stderr, "dashboard-replace-ca: -tls-dir cannot be combined with -dir or -config")
		return 2
	}

	targetTLSDir := *tlsDir
	if targetTLSDir == "" {
		cfgPath := operatorConfigPath(*dir, *config)
		if _, err := os.Stat(cfgPath); err != nil {
			fmt.Fprintf(stderr, "dashboard-replace-ca: read %s: %v\n", cfgPath, err)
			return 1
		}
		cfg, err := app.ReadConfig(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "dashboard-replace-ca: %v\n", err)
			return 1
		}
		if cfg.Identity.LedgerPath == "" {
			fmt.Fprintf(stderr, "dashboard-replace-ca: %s has no identity.ledger_path\n", cfgPath)
			return 1
		}
		targetTLSDir = filepath.Join(filepath.Dir(cfg.Identity.LedgerPath), "tls")
	}

	res, err := dashboard.ReplaceCA(targetTLSDir)
	if err != nil {
		fmt.Fprintf(stderr, "dashboard-replace-ca: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Archived old local root: %s\n", res.ArchivePath)
	fmt.Fprintf(stdout, "Archived old root SHA-256: %s\n", res.OldFingerprint)
	fmt.Fprintf(stdout, "New local root: %s\n", res.CACertPath)
	fmt.Fprintf(stdout, "New local root SHA-256: %s\n", res.NewFingerprint)
	fmt.Fprintln(stdout, "Restart the dashboard so it serves certificates signed by the new local root, then install the new local root on each device that connects.")
	return 0
}
