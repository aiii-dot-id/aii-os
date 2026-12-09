//go:build (linux && !android) || (darwin && !ios) || windows

package pluginhost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/helpertest"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

// capacityProbeAsked is set in the environment of internal/app's test
// program when the qualification asks it for the host's capacity
// (TestVoiceQualificationCapacity skips without it).
const capacityProbeAsked = "AII_VOICE_QUALIFICATION_CAPACITY"

// voiceRow is one row of the Windows voice qualification: the run's inputs,
// and what the row asks of the host's selection.
type voiceRow struct {
	pkg, sha256 string // the signed package, and its digest as the run read it
	models      string // each model at its declared path
	assets      string // each runtime archive by its address's last segment
	recordings  string // private-0.pcm to private-3.pcm
	probe       string // internal/app's test program, which measures capacity
	evidence    string // this row's own folder
	expected    string // the component set the host's selection must choose
	budget      bool   // an operator plugin memory budget between Small and Full
	// A store whose write lock is held for storeHold each time a write of the
	// host's waits for it; the host must then have said a storage call of
	// slowAtLeast or more.
	storeHold, slowAtLeast time.Duration
}

// THE WINDOWS VOICE QUALIFICATION: voice's installed journeys, run against
// the signed voice package the operator's inputs directory holds, whichever
// build that is (the operator's ruling of 2026-10-07: the latest voice
// plugin build). A new voice release needs no change here: the package's
// digest, id and version are read at run time and recorded.
//
//	AII_WINDOWS_VOICE_FIXTURE   the inputs directory: exactly one signed
//	                            *.aiiospkg; assets/, each runtime archive by
//	                            its address's last segment; models/, each
//	                            model at its declared path; recordings/,
//	                            private-0.pcm to private-3.pcm (16 kHz mono
//	                            16-bit, one speaker)
//	AII_WINDOWS_VOICE_EVIDENCE  a directory; each run makes a new folder of
//	                            its own under it
//
// Without both it is skipped, by name; with AII_REQUIRED_WINDOWS_QUALIFICATION=1
// (test/native-run.sh sets it where the operator's profile names the inputs)
// it fails. The fixtures' own self-test runs first; then each journey twice:
// natural, where the host must choose the Full set, and budget, where an
// operator budget must make it choose Small. Every row's activation receipt
// must say tier 3, the set the row expects, and passed.
func TestWindowsVoiceQualification(t *testing.T) {
	inputs, out := os.Getenv("AII_WINDOWS_VOICE_FIXTURE"), os.Getenv("AII_WINDOWS_VOICE_EVIDENCE")
	refuse := t.Skip
	if os.Getenv("AII_REQUIRED_WINDOWS_QUALIFICATION") == "1" {
		refuse = t.Fatal
	}
	if inputs == "" || out == "" {
		refuse("the Windows voice qualification needs AII_WINDOWS_VOICE_FIXTURE (its inputs directory) and AII_WINDOWS_VOICE_EVIDENCE (where its evidence goes)")
	}
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		refuse("the Windows voice qualification's rows are the package's windows-x86_64 sets; this is " + runtime.GOOS + "/" + runtime.GOARCH)
	}
	pkg := onlyPackage(t, inputs)
	raw, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	roots := packagefmt.ShippedRoots()
	roots.Revocation = packagefmt.LoadRevocationStatus(t.TempDir(), roots, nil)
	verified, err := packagefmt.VerifyFile(pkg, roots)
	if err != nil {
		t.Fatalf("%s does not verify against the roots this build ships: %v", pkg, err)
	}
	if verified.Tier != packagefmt.TierT3 {
		t.Fatalf("%s verifies at %v, not T3", pkg, verified.Tier)
	}
	if err := os.MkdirAll(out, 0700); err != nil {
		t.Fatal(err)
	}
	run, err := os.MkdirTemp(out, "voice-qualification-"+time.Now().UTC().Format("20060102T150405Z")+"-")
	if err != nil {
		t.Fatal(err)
	}
	record := qualificationRecord(filepath.Base(pkg), verified.Manifest.ID, verified.Manifest.Version, digest,
		version.Authored(), runtime.GOOS+"/"+runtime.GOARCH, time.Now())
	var rows []map[string]any
	t.Cleanup(func() {
		if err := writeQualification(run, record, rows, !t.Failed(), time.Now()); err != nil {
			t.Error(err)
		}
	})
	t.Logf("voice qualification: %s %s (sha256 %s) on host %s; evidence in %s", verified.Manifest.ID, verified.Manifest.Version, digest, version.Authored(), run)

	base := voiceRow{pkg: pkg, sha256: digest, models: filepath.Join(inputs, "models"), assets: filepath.Join(inputs, "assets"),
		recordings: filepath.Join(inputs, "recordings"), probe: buildCapacityProbe(t)}
	// The fixtures' own parts first; the rows run whatever it says.
	rows = append(rows, selftestRow(t.Run("selftest", journeySelfTest)))
	for _, j := range voiceJourneys {
		for _, mode := range voiceModes {
			r := base
			name := rowName(mode, j.name)
			r.evidence = filepath.Join(run, name)
			r.budget = mode == "budget"
			r.expected = expectedSet(r.budget)
			if j.held {
				r.storeHold, r.slowAtLeast = 2500*time.Millisecond, 1500*time.Millisecond
			}
			began := time.Now()
			passed := t.Run(name, func(t *testing.T) { j.journey(t, r) })
			said, err := voiceReceipt(r)
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			rows = append(rows, journeyRow(name, r.expected, passed && err == nil, said, time.Since(began).Seconds()))
		}
	}
}

// THE RECORD'S SHAPE IS WHAT THE CUT READS. aii-release-tools'
// cut/steps/voice-qualification.py holds qualification.json to the
// release: its package, system and host version, and the
// eleven rows once each. These are the record's only writers, and
// TestTheQualificationRecordKeepsTheShapeTheCutReads pins their bytes.

// voiceJourneys are the journeys, each run once in each of voiceModes.
var voiceJourneys = []struct {
	name    string
	journey func(*testing.T, voiceRow)
	held    bool
}{
	{"standard", journeyStandard, false},
	{"language", journeyLanguage, false},
	{"replyvoice", journeyReplyVoice, false},
	{"latesettings", journeyLateSettings, false},
	{"replacement", journeyReplacement, false},
	{"storeheld", journeyStandard, true},
}

var voiceModes = []string{"natural", "budget"}

// rowName is a journey row's name in its mode: natural-standard, budget-storeheld.
func rowName(mode, journey string) string { return mode + "-" + journey }

// expectedSet is the set a row expects the host to choose.
func expectedSet(budget bool) string {
	if budget {
		return "windows-x86_64-small"
	}
	return "windows-x86_64-full"
}

func qualificationRecord(pkg, id, ver, digest, hostVersion, system string, started time.Time) map[string]any {
	return map[string]any{"package": pkg, "package_id": id, "package_version": ver, "package_sha256": digest,
		"host_version": hostVersion, "system": system, "started_utc": started.UTC().Format(time.RFC3339)}
}

func selftestRow(passed bool) map[string]any {
	return map[string]any{"row": "selftest", "passed": passed}
}

func journeyRow(name, expected string, passed bool, receipt string, seconds float64) map[string]any {
	return map[string]any{"row": name, "expected": expected, "passed": passed, "receipt": receipt, "seconds": seconds}
}

// writeQualification writes the run's record into its folder, with its
// rows and its verdict.
func writeQualification(run string, record map[string]any, rows []map[string]any, passed bool, ended time.Time) error {
	record["rows"], record["passed"], record["ended_utc"] = rows, passed, ended.UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(run, "qualification.json"), append(data, '\n'), 0600)
}

// onlyPackage is the one signed package in the inputs directory.
func onlyPackage(t *testing.T, inputs string) string {
	t.Helper()
	entries, err := os.ReadDir(inputs)
	if err != nil {
		t.Fatalf("the inputs directory (AII_WINDOWS_VOICE_FIXTURE): %v", err)
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".aiiospkg") {
			found = append(found, filepath.Join(inputs, e.Name()))
		}
	}
	if len(found) != 1 {
		t.Fatalf("the inputs directory %s holds %d signed packages (*.aiiospkg): the qualification runs exactly one", inputs, len(found))
	}
	return found[0]
}

// resolveCapacityProbe resolves internal/app's test program, whose
// TestVoiceQualificationCapacity is the host's production capacity
// measurement (this package cannot import internal/app). When
// AII_TEST_HELPERS_DIR is set, it verifies the prebuilt app.test
// executable against the manifest and fails closed without invoking go.
func resolveCapacityProbe(t *testing.T) (string, error) {
	t.Helper()
	if sel, prebuilt, err := helpertest.Resolve("app.test"); err != nil {
		return "", fmt.Errorf("resolve prebuilt capacity probe (app.test): %w", err)
	} else if prebuilt {
		t.Log(helpertest.FormatLog("pluginhost.capacity_probe", sel, "app.test"))
		return sel.Paths["app.test"], nil
	}
	probe := filepath.Join(t.TempDir(), "capacity.test")
	if runtime.GOOS == "windows" {
		probe += ".exe"
	}
	if out, err := exec.Command("go", "test", "-buildvcs=false", "-c", "-o", probe, "../app").CombinedOutput(); err != nil {
		return "", fmt.Errorf("build internal/app's test program for the capacity measurement: %v\n%s", err, out)
	}
	return probe, nil
}

// buildCapacityProbe returns internal/app's test program or fails the test.
func buildCapacityProbe(t *testing.T) string {
	t.Helper()
	probe, err := resolveCapacityProbe(t)
	if err != nil {
		t.Fatal(err)
	}
	return probe
}

func copyStampedDirWithout(t *testing.T, srcDir, omitFile string) string {
	t.Helper()
	dst := t.TempDir()
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatalf("read stamped dir %s: %v", srcDir, err)
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() == omitFile {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(srcDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o600)
		if e.Name() != helpertest.ManifestName {
			mode = 0o700
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), raw, mode); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

func TestCapacityProbeResolvesPrebuiltWithoutGoAndFailsClosed(t *testing.T) {
	trip := helpertest.NewGoTripwire(t)

	// Prove the shared bounded exit-99 tripwire intercepts "go" on this OS.
	t.Run("tripwire_catches_go_attempt", func(t *testing.T) {
		trip.VerifySelfCheck(t, runSubprocess)
	})

	appHelper := helpertest.PlatformName("app.test")
	if helpertest.BuildStamped() {
		dir := strings.TrimSpace(os.Getenv(helpertest.EnvDir))
		if dir == "" {
			t.Fatalf("%s must be set for a build-stamped binary", helpertest.EnvDir)
		}

		t.Run("stamped_positive_selects_prebuilt_app_test", func(t *testing.T) {
			trip.Setenv(t)
			wantPath, err := filepath.Abs(filepath.Join(dir, appHelper))
			if err != nil {
				t.Fatal(err)
			}
			got, err := resolveCapacityProbe(t)
			if err != nil {
				t.Fatalf("resolveCapacityProbe with stamped %s failed: %v", appHelper, err)
			}
			if got != wantPath {
				t.Fatalf("resolveCapacityProbe = %q, want %q", got, wantPath)
			}
			trip.AssertUnused(t)
		})

		t.Run("stamped_missing_app_test_fails_closed", func(t *testing.T) {
			badDir := copyStampedDirWithout(t, dir, appHelper)
			t.Setenv(helpertest.EnvDir, badDir)
			trip.Setenv(t)
			got, err := resolveCapacityProbe(t)
			if err == nil {
				t.Fatalf("expected fail-closed error when stamped %s is missing, got %q", appHelper, got)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("helpertest: stat helper %q:", appHelper)) || !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected prebuilt missing-helper error wrapping ErrNotExist, got: %v", err)
			}
			trip.AssertUnused(t)
		})

		t.Run("stamped_tampered_app_test_fails_closed", func(t *testing.T) {
			badDir := copyStampedDirWithout(t, dir, "")
			if err := os.WriteFile(filepath.Join(badDir, appHelper), []byte("tampered"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(helpertest.EnvDir, badDir)
			trip.Setenv(t)
			got, err := resolveCapacityProbe(t)
			if err == nil {
				t.Fatalf("expected fail-closed error when stamped %s is tampered, got %q", appHelper, got)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("helpertest: helper %q sha256 mismatch:", appHelper)) {
				t.Fatalf("expected prebuilt sha256 mismatch error, got: %v", err)
			}
			trip.AssertUnused(t)
		})
		return
	}

	const commitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	t.Run("valid_prebuilt_without_go", func(t *testing.T) {
		st := helpertest.StageDir(t, commitA, "app.test")
		t.Setenv(helpertest.EnvDir, st.Dir)
		t.Setenv(helpertest.EnvCommit, st.Commit)
		t.Setenv(helpertest.EnvManifestSHA256, st.ManifestSHA256)
		trip.Setenv(t)
		got, err := resolveCapacityProbe(t)
		if err != nil {
			t.Fatalf("resolveCapacityProbe failed with valid prebuilt app.test: %v", err)
		}
		if got != st.Files["app.test"] {
			t.Fatalf("resolveCapacityProbe = %q, want %q", got, st.Files["app.test"])
		}
		trip.AssertUnused(t)
	})

	t.Run("missing_app_test_fails_closed", func(t *testing.T) {
		st := helpertest.StageDir(t, commitA, "aii")
		t.Setenv(helpertest.EnvDir, st.Dir)
		t.Setenv(helpertest.EnvCommit, st.Commit)
		t.Setenv(helpertest.EnvManifestSHA256, st.ManifestSHA256)
		trip.Setenv(t)
		got, err := resolveCapacityProbe(t)
		if err == nil {
			t.Fatalf("expected fail-closed error when app.test absent from manifest, got %q", got)
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("helpertest: helper %q missing from %s", appHelper, helpertest.ManifestName)) {
			t.Fatalf("expected prebuilt missing-from-manifest error, got: %v", err)
		}
		trip.AssertUnused(t)
	})

	t.Run("tampered_app_test_fails_closed", func(t *testing.T) {
		st := helpertest.StageDir(t, commitA, "app.test")
		if err := os.WriteFile(st.Files["app.test"], []byte("tampered"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(helpertest.EnvDir, st.Dir)
		t.Setenv(helpertest.EnvCommit, st.Commit)
		t.Setenv(helpertest.EnvManifestSHA256, st.ManifestSHA256)
		trip.Setenv(t)
		got, err := resolveCapacityProbe(t)
		if err == nil {
			t.Fatalf("expected fail-closed error on tampered app.test, got %q", got)
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("helpertest: helper %q sha256 mismatch:", appHelper)) {
			t.Fatalf("expected prebuilt sha256 mismatch error, got: %v", err)
		}
		trip.AssertUnused(t)
	})
}

// voiceReceipt reads a row's activation receipt and holds it to the row:
// tier 3, the set the row expects, and passed.
func voiceReceipt(r voiceRow) (string, error) {
	entries, err := os.ReadDir(r.evidence)
	if err != nil {
		return "", fmt.Errorf("no activation receipt: %v", err)
	}
	var found []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "-activation.json") {
			found = append(found, filepath.Join(r.evidence, e.Name()))
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%d activation receipts, not one", len(found))
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		return "", err
	}
	var got struct {
		Tier       packagefmt.Tier `json:"tier"`
		Variant    string          `json:"variant"`
		Passed     bool            `json:"passed"`
		Activation float64         `json:"activation_seconds"`
		Slowest    float64         `json:"host_storage_call_slowest_seconds"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		return "", fmt.Errorf("the activation receipt: %v", err)
	}
	said := fmt.Sprintf("tier=%v set=%s passed=%v activation=%.1fs slowest_storage_call=%gs", got.Tier, got.Variant, got.Passed, got.Activation, got.Slowest)
	if got.Tier != packagefmt.TierT3 || got.Variant != r.expected || !got.Passed {
		return said, fmt.Errorf("receipt not as required (tier T3, set %s, passed): %s", r.expected, said)
	}
	return said, nil
}
