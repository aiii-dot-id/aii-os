package continuity

import (
	"errors"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestSnapshotAccessPlatformSelectionAcrossAllShippedRows(t *testing.T) {
	rows := []struct {
		goos            string
		goarch          string
		wantImpl        string
		wantUnavailable bool
		wantTests       []string
		denyTests       []string
	}{
		{
			goos:            "linux",
			goarch:          "amd64",
			wantImpl:        "snapshot_access_other.go",
			wantUnavailable: false,
			denyTests:       []string{"snapshot_access_darwin_test.go", "snapshot_access_ios_test.go"},
		},
		{
			goos:            "android",
			goarch:          "arm64",
			wantImpl:        "snapshot_access_other.go",
			wantUnavailable: false,
			denyTests:       []string{"snapshot_access_darwin_test.go", "snapshot_access_ios_test.go"},
		},
		{
			goos:            "darwin",
			goarch:          "arm64",
			wantImpl:        "snapshot_access_darwin.go",
			wantUnavailable: false,
			wantTests:       []string{"snapshot_access_darwin_test.go"},
			denyTests:       []string{"snapshot_access_ios_test.go"},
		},
		{
			goos:            "ios",
			goarch:          "arm64",
			wantImpl:        "snapshot_access_ios.go",
			wantUnavailable: true,
			wantTests:       []string{"snapshot_access_ios_test.go"},
			denyTests:       []string{"snapshot_access_darwin_test.go"},
		},
		{
			goos:            "windows",
			goarch:          "amd64",
			wantImpl:        "snapshot_access_windows.go",
			wantUnavailable: false,
			denyTests:       []string{"snapshot_access_darwin_test.go", "snapshot_access_ios_test.go"},
		},
	}

	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		t.Run(row.goos+"/"+row.goarch, func(t *testing.T) {
			ctx := build.Default
			ctx.GOOS = row.goos
			ctx.GOARCH = row.goarch
			ctx.CgoEnabled = false
			pkg, err := ctx.ImportDir(dir, 0)
			if err != nil {
				t.Fatalf("ImportDir(%s/%s): %v", row.goos, row.goarch, err)
			}
			var impls []string
			for _, f := range pkg.GoFiles {
				if strings.HasPrefix(f, "snapshot_access_") {
					impls = append(impls, f)
				}
			}
			if !slices.Equal(impls, []string{row.wantImpl}) {
				t.Fatalf("selected impls=%v, want [%s]", impls, row.wantImpl)
			}
			gotUnavailable, found := parseSnapshotStagingUnavailableConst(t, filepath.Join(dir, row.wantImpl))
			if !found || gotUnavailable != row.wantUnavailable {
				t.Fatalf("%s snapshotStagingUnavailable=(%v, found=%v), want (%v, true)", row.wantImpl, gotUnavailable, found, row.wantUnavailable)
			}
			for _, wantT := range row.wantTests {
				if !slices.Contains(pkg.TestGoFiles, wantT) {
					t.Errorf("expected test file %s to be selected, got %v", wantT, pkg.TestGoFiles)
				}
			}
			for _, denyT := range row.denyTests {
				if slices.Contains(pkg.TestGoFiles, denyT) {
					t.Errorf("test file %s must not be selected on %s/%s", denyT, row.goos, row.goarch)
				}
			}
		})
	}
}

func parseSnapshotStagingUnavailableConst(t *testing.T, path string) (bool, bool) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if name.Name != "snapshotStagingUnavailable" || i >= len(vs.Values) {
					continue
				}
				if id, ok := vs.Values[i].(*ast.Ident); ok {
					switch id.Name {
					case "true":
						return true, true
					case "false":
						return false, true
					}
				}
			}
		}
	}
	return false, false
}

func TestPrivateSnapshotRootFailsClosedWhenAccessCheckRefuses(t *testing.T) {
	a, _, _ := maintAppWithRecovery(t)
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)
	wantErr := errors.New("snapshot capture requires a verified private root on ios")
	if _, err := a.continuity.takeSnapshotWith(t.Context(), cfg, dir, false, func(string) (bool, error) {
		return false, wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("expected %v from production capture path, got %v", wantErr, err)
	}
	if _, err := a.continuity.takeSnapshotWith(t.Context(), cfg, dir, false, func(string) (bool, error) {
		return false, nil
	}); err == nil || !strings.Contains(err.Error(), "accessible to other accounts") {
		t.Fatalf("expected refusal when access check returns false, got %v", err)
	}
	hasDebris, probeErr := hasSnapshotDebris(cfg.PrivateDataDir, dir)
	if probeErr != nil || hasDebris {
		t.Fatalf("refused capture must leave no staging artifacts, got hasDebris=%v err=%v", hasDebris, probeErr)
	}
	if kept, _ := keptSnapshots(dir); len(kept) != 0 {
		t.Fatalf("refused capture must publish no snapshot, got %+v", kept)
	}
}

func TestContinuityStatusNamesUnavailableOperationsOnIOSAndKeepsSupportedControl(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	now := time.Now()
	refuseIOS := func(string) (bool, error) {
		return false, errors.New("snapshot capture requires a verified private root on ios")
	}

	iosEmpty, err := a.continuity.continuityReadWith("", now, true)
	if err != nil {
		t.Fatalf("ios empty status: %v", err)
	}
	for _, forbidden := range []string{
		"the daily pass makes the first",
		"backup.take makes one now",
		"backup.verify proves one",
		"encryption: on",
		"database checks and housekeeping only",
	} {
		if strings.Contains(iosEmpty, forbidden) {
			t.Errorf("ios empty-store status must not contain %q:\n%s", forbidden, iosEmpty)
		}
	}
	for _, want := range []string{
		"backup.take",
		"backup.verify",
		"adopting a kept snapshot",
		"unavailable on iOS",
		"FAILED",
		"alerting your operator",
	} {
		if !strings.Contains(iosEmpty, want) {
			t.Errorf("ios empty-store status must contain %q:\n%s", want, iosEmpty)
		}
	}

	a.continuity.runMaintenanceWith(t.Context(), refuseIOS)
	st, ok, err := a.store.ContinuityStatus()
	if err != nil || !ok || st.Outcome != store.ContinuityFailed || !strings.Contains(st.Detail, "ios") {
		t.Fatalf("expected ContinuityFailed with ios refusal detail, got ok=%v st=%+v err=%v", ok, st, err)
	}
	msgs, err := a.store.UndeliveredFor("operator")
	if err != nil {
		t.Fatal(err)
	}
	var backupAlerted bool
	for _, m := range msgs {
		if strings.Contains(m.Content, "[maintenance] backup:") && strings.Contains(m.Content, "ios") {
			backupAlerted = true
			break
		}
	}
	if !backupAlerted {
		t.Fatalf("expected operator outbox [maintenance] backup alert naming ios, got %+v", msgs)
	}

	hostEmpty, err := a.continuity.continuityReadWith("", now, false)
	if err != nil {
		t.Fatalf("host empty status: %v", err)
	}
	for _, want := range []string{"the daily pass makes the first", "backup.take makes one now", "backup.verify proves one", "encryption: on"} {
		if !strings.Contains(hostEmpty, want) {
			t.Errorf("supported-host empty-store status must contain %q:\n%s", want, hostEmpty)
		}
	}

	var encName string
	if !snapshotStagingUnavailable {
		appendFixtureEvent(t, a, keyPath, "exp_ios_status")
		made, err := a.continuity.takeOnDemand(t.Context(), false, now)
		if err != nil {
			t.Fatalf("takeOnDemand: %v", err)
		}
		encName = made.Name
	} else {
		dir := a.backupsDir(a.configSnapshot())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		encName = "ledger-" + stampAt(now.Add(-time.Hour)) + "-seq10" + escrow.SnapshotSuffix
		if err := os.WriteFile(filepath.Join(dir, encName), []byte("ciphertext"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	iosNamed, err := a.continuity.continuityReadWith(encName, now, true)
	if err != nil {
		t.Fatalf("ios named encrypted status: %v", err)
	}
	for _, forbidden := range []string{"opens it in scratch", "work action=backup.verify id="} {
		if strings.Contains(iosNamed, forbidden) {
			t.Errorf("ios named encrypted snapshot must not contain %q:\n%s", forbidden, iosNamed)
		}
	}
	for _, want := range []string{"backup.verify", "adopting a kept snapshot", "unavailable on iOS"} {
		if !strings.Contains(iosNamed, want) {
			t.Errorf("ios named encrypted snapshot must contain %q:\n%s", want, iosNamed)
		}
	}

	hostNamed, err := a.continuity.continuityReadWith(encName, now, false)
	if err != nil {
		t.Fatalf("host named encrypted status: %v", err)
	}
	wantHostVerify := "work action=backup.verify id=" + encName + " opens it in scratch, proves it and removes the scratch"
	if !strings.Contains(hostNamed, wantHostVerify) {
		t.Errorf("supported-host named encrypted snapshot must contain %q:\n%s", wantHostVerify, hostNamed)
	}
}

func TestSweepSnapshotDebrisAtBootSilentWhenEmptyAndPreservesDebrisWhenUnverified(t *testing.T) {
	refuseIOS := func(string) (bool, error) {
		return false, errors.New("snapshot capture requires a verified private root on ios")
	}

	t.Run("empty_and_nonmatching_lookalikes_log_no_preserved_notice", func(t *testing.T) {
		a, _, _ := maintApp(t)
		cfg := a.configSnapshot()
		logs := logsink.CaptureForTest(t)

		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, refuseIOS, os.ReadDir)
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("absent backups dir must not log preserved-debris notice:\n%s", logs.String())
		}

		dir := a.backupsDir(cfg)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		logs.Reset()
		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, refuseIOS, os.ReadDir)
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("empty backups dir must not log preserved-debris notice:\n%s", logs.String())
		}

		lookalikeReplaced := filepath.Join(dir, ".snapshot-replaced-98765.tmp")
		lookalikeShort := filepath.Join(dir, ".snap-98765.tmp")
		lookalikeFile := filepath.Join(dir, "ledger-20261123T040000Z-seq1.aii-snap.tmp")
		for _, d := range []string{lookalikeReplaced, lookalikeShort} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(lookalikeFile, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		logs.Reset()
		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, refuseIOS, os.ReadDir)
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("nonmatching lookalikes must not log preserved-debris notice:\n%s", logs.String())
		}
		for _, p := range []string{lookalikeReplaced, lookalikeShort, lookalikeFile} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("lookalike %s must remain untouched: %v", p, err)
			}
		}
	})

	t.Run("private_work_debris_preserved_with_notice", func(t *testing.T) {
		a, _, _ := maintApp(t)
		cfg := a.configSnapshot()
		debris := filepath.Join(cfg.PrivateDataDir, ".aii-snapshot-clear-12345.tmp")
		if err := os.MkdirAll(debris, 0o700); err != nil {
			t.Fatal(err)
		}
		logs := logsink.CaptureForTest(t)
		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, refuseIOS, os.ReadDir)
		if _, err := os.Stat(debris); err != nil {
			t.Fatalf("unverified root must preserve private work debris: %v", err)
		}
		if !logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("expected preserved-debris notice when private work debris exists:\n%s", logs.String())
		}
	})

	t.Run("backup_work_dir_debris_preserved_with_notice", func(t *testing.T) {
		a, _, _ := maintApp(t)
		cfg := a.configSnapshot()
		dir := a.backupsDir(cfg)
		workDir := filepath.Join(dir, ".snapshot-98765.tmp")
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			t.Fatal(err)
		}
		logs := logsink.CaptureForTest(t)
		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, refuseIOS, os.ReadDir)
		if _, err := os.Stat(workDir); err != nil {
			t.Fatalf("unverified root must preserve backup work dir: %v", err)
		}
		if !logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("expected preserved-debris notice when backup work dir exists:\n%s", logs.String())
		}
	})

	t.Run("backup_cipher_file_debris_preserved_with_notice", func(t *testing.T) {
		a, _, _ := maintApp(t)
		cfg := a.configSnapshot()
		dir := a.backupsDir(cfg)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cipherTmp := filepath.Join(dir, ".snapshot-98765"+escrow.SnapshotSuffix+".tmp")
		if err := os.WriteFile(cipherTmp, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		logs := logsink.CaptureForTest(t)
		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, refuseIOS, os.ReadDir)
		if _, err := os.Stat(cipherTmp); err != nil {
			t.Fatalf("unverified root must preserve partial cipher file: %v", err)
		}
		if !logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("expected preserved-debris notice when partial cipher file exists:\n%s", logs.String())
		}
	})

	t.Run("read_dir_error_skips_sweep_without_claiming_debris", func(t *testing.T) {
		a, _, _ := maintApp(t)
		cfg := a.configSnapshot()
		dir := a.backupsDir(cfg)
		privDebris := filepath.Join(cfg.PrivateDataDir, ".aii-snapshot-clear-55555.tmp")
		backupDebris := filepath.Join(dir, ".snapshot-55555.tmp")
		if err := os.MkdirAll(privDebris, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(backupDebris, 0o700); err != nil {
			t.Fatal(err)
		}

		wantErr := errors.New("simulated directory inspection failure")
		failReadDir := func(string) ([]os.DirEntry, error) { return nil, wantErr }

		accessCalled := 0
		checkRefuse := func(p string) (bool, error) {
			accessCalled++
			return refuseIOS(p)
		}
		logs := logsink.CaptureForTest(t)
		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, checkRefuse, failReadDir)
		if accessCalled != 0 {
			t.Fatalf("probe error must stop before privacy check, got %d calls", accessCalled)
		}
		if !logs.Contains("skipped snapshot debris sweep") || !logs.Contains(wantErr.Error()) {
			t.Fatalf("expected skipped-sweep probe error log:\n%s", logs.String())
		}
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("probe error must not claim debris was preserved:\n%s", logs.String())
		}

		checkAllow := func(string) (bool, error) {
			accessCalled++
			return true, nil
		}
		logs.Reset()
		a.continuity.sweepSnapshotDebrisAtBootWith(cfg, checkAllow, failReadDir)
		if accessCalled != 0 {
			t.Fatalf("probe error must stop before privacy check on allowing host too, got %d calls", accessCalled)
		}
		if !logs.Contains("skipped snapshot debris sweep") || !logs.Contains(wantErr.Error()) {
			t.Fatalf("expected skipped-sweep probe error log on allowing host:\n%s", logs.String())
		}
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("probe error must not claim debris was preserved on allowing host:\n%s", logs.String())
		}
		for _, p := range []string{privDebris, backupDebris} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("both cleanup paths must stay untouched on probe error (%s): %v", p, err)
			}
		}
	})

	t.Run("redirected_folder_ancestor_link_and_out_of_layout_refused_before_enumeration", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink triggers are Unix-only")
		}
		a, _, _ := maintApp(t)
		cfg := a.configSnapshot()
		accessCalled := 0
		check := func(p string) (bool, error) {
			accessCalled++
			return refuseIOS(p)
		}
		listed := 0
		readDir := func(string) ([]os.DirEntry, error) {
			listed++
			return nil, errors.New("a folder was listed before the layout was verified")
		}
		logs := logsink.CaptureForTest(t)

		atFolder := filepath.Join(t.TempDir(), "data-link")
		if err := os.Symlink(cfg.PrivateDataDir, atFolder); err != nil {
			t.Fatal(err)
		}
		redirected := cfg
		redirected.PrivateDataDir = atFolder
		a.continuity.sweepSnapshotDebrisAtBootWith(redirected, check, readDir)
		if accessCalled != 0 || listed != 0 {
			t.Fatalf("a redirected data folder must refuse before listing or checkAccess, got %d listings and %d checkAccess calls", listed, accessCalled)
		}
		if !logs.Contains("skipped snapshot debris sweep") || !logs.Contains("redirected") {
			t.Fatalf("expected skipped-sweep redirected refusal log:\n%s", logs.String())
		}
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("empty redirected directory must not claim debris was preserved:\n%s", logs.String())
		}

		linkParent := filepath.Join(t.TempDir(), "via-link")
		if err := os.Symlink(filepath.Dir(cfg.PrivateDataDir), linkParent); err != nil {
			t.Fatal(err)
		}
		above := cfg
		above.PrivateDataDir = filepath.Join(linkParent, filepath.Base(cfg.PrivateDataDir))
		logs.Reset()
		a.continuity.sweepSnapshotDebrisAtBootWith(above, check, readDir)
		if accessCalled != 0 || listed != 0 {
			t.Fatalf("a data folder named through a link above it, its live files named otherwise, must refuse before listing or checkAccess, got %d listings and %d checkAccess calls", listed, accessCalled)
		}
		if !logs.Contains("skipped snapshot debris sweep") || !logs.Contains("share the installation") {
			t.Fatalf("expected skipped-sweep layout refusal log for a link above the data folder:\n%s", logs.String())
		}
		if logs.Contains("redirected") {
			t.Fatalf("a link above the data folder must not be refused as redirected:\n%s", logs.String())
		}
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("empty directory below a link must not claim debris was preserved:\n%s", logs.String())
		}

		otherDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		outside := cfg
		outside.PrivateDataDir = otherDir
		logs.Reset()
		a.continuity.sweepSnapshotDebrisAtBootWith(outside, check, readDir)
		if accessCalled != 0 || listed != 0 {
			t.Fatalf("out-of-layout backups must refuse before listing or checkAccess, got %d listings and %d checkAccess calls", listed, accessCalled)
		}
		if !logs.Contains("skipped snapshot debris sweep") || !logs.Contains("share the installation") {
			t.Fatalf("expected skipped-sweep out-of-layout refusal log:\n%s", logs.String())
		}
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("empty out-of-layout directory must not claim debris was preserved:\n%s", logs.String())
		}
	})

	t.Run("public_sweep_unverified_root_empty_then_debris", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX chmod 0755 unverified-root trigger is Unix-only")
		}
		a, _, _ := maintApp(t)
		cfg := a.configSnapshot()
		if err := os.Chmod(cfg.PrivateDataDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(cfg.PrivateDataDir, 0o700) })

		logs := logsink.CaptureForTest(t)
		a.continuity.SweepSnapshotDebrisAtBoot(cfg)
		if logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("public SweepSnapshotDebrisAtBoot on empty unverified root must not log preserved-debris notice:\n%s", logs.String())
		}

		dir := a.backupsDir(cfg)
		workDir := filepath.Join(dir, ".snapshot-24680.tmp")
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			t.Fatal(err)
		}
		logs.Reset()
		a.continuity.SweepSnapshotDebrisAtBoot(cfg)
		if _, err := os.Stat(workDir); err != nil {
			t.Fatalf("public SweepSnapshotDebrisAtBoot on unverified root must preserve debris: %v", err)
		}
		if !logs.Contains("preserved interrupted snapshot work") {
			t.Fatalf("public SweepSnapshotDebrisAtBoot on unverified root with debris must log notice:\n%s", logs.String())
		}
	})
}
