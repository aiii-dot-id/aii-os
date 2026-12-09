package test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// THE WINDOWS VOICE QUALIFICATION'S RECEIPT COMES BACK, BOUND TO ITS RUN. The guest's script gives
// the dedicated phase a folder of this run's own, one that did not exist before it, and copies the one receipt found
// there to where the runner fetches it; the runner writes its sha256 into native.log beside the commit, and a run
// whose receipt did not come back does not count. Read here from --scripts-only, and the guest's lines run in sh with
func TestTheVoiceQualificationsReceiptComesBackBoundToItsRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the runner runs on the Linux and Mac hosts")
	}
	inputs, evidence := t.TempDir(), t.TempDir()
	env := []string{"AII_WINDOWS_VOICE_FIXTURE=" + inputs, "AII_WINDOWS_VOICE_EVIDENCE=" + evidence}
	remote, out, code := nativeRunDry(t, "windows", env...)
	if code != 3 {
		t.Fatalf("exit %d (%s)", code, out)
	}
	folder := regexp.MustCompile(`AII_WINDOWS_VOICE_EVIDENCE='(` + regexp.QuoteMeta(evidence) + `/aii-native-[0-9a-f]+-[0-9a-f]{16})'`)
	m := folder.FindStringSubmatch(remote)
	if m == nil {
		t.Fatalf("the dedicated phase is not given a folder of the run's own under the evidence directory:\n%s", remote)
	}
	again, _, _ := nativeRunDry(t, "windows", env...)
	if n := folder.FindStringSubmatch(again); n == nil || n[1] == m[1] {
		t.Fatalf("two runs share the qualification's folder %q", m[1])
	}
	a, b := strings.Index(remote, "rc=$?; q="), strings.Index(remote, "(exit $rc)")
	if a < 0 || b < a {
		t.Fatalf("no qualification lines in the guest's script:\n%s", remote)
	}
	block := remote[a : b+len("(exit $rc)")]
	copied := regexp.MustCompile(`aii-native-[0-9a-f]+-[0-9a-f]{16}\.qualification\.json`)
	name := copied.FindString(block)
	if name == "" || !strings.Contains(m[1], strings.TrimSuffix(name, ".qualification.json")) {
		t.Fatalf("the receipt is not copied under the run's own attempt to where the runner fetches it:\n%s", block)
	}

	guestIn := func(t *testing.T, profile, block, suite, mode string) (said string, exit string) {
		t.Helper()
		bin := t.TempDir()
		stub := `#!/bin/sh
[ "$1 $2 $3" = "test/native-suite.sh --one internal/pluginhost" ] || exit 0
echo dedicated-part-ran
d="$AII_WINDOWS_VOICE_EVIDENCE/voice-qualification-20261119T000000Z-1"
case "$FAKE" in
one|failed) mkdir -p "$d" && echo '{"passed":true}' > "$d/qualification.json" ;;
two) mkdir -p "$d" "$d-2" && echo '{}' > "$d/qualification.json" && echo '{}' > "$d-2/qualification.json" ;;
esac
[ "$FAKE" != failed ] || exit 1
`
		if err := os.WriteFile(filepath.Join(bin, "sh"), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
		sh := exec.Command("sh", "-c", "(exit "+suite+")\n"+block+"\necho EXIT=$?")
		sh.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin:/bin", "USERPROFILE=" + profile, "FAKE=" + mode}
		got, err := sh.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, got)
		}
		said = string(got)
		i := strings.LastIndex(said, "EXIT=")
		return said, strings.TrimSpace(said[i+len("EXIT="):])
	}
	guest := func(t *testing.T, suite, mode string) (profile, said string, exit string) {
		t.Helper()
		profile = t.TempDir()
		said, exit = guestIn(t, profile, block, suite, mode)
		return profile, said, exit
	}
	fetched := func(profile string) string {
		b, _ := os.ReadFile(filepath.Join(profile, name))
		return string(b)
	}
	reset := func(t *testing.T) {
		t.Helper()
		if err := os.RemoveAll(m[1]); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("one receipt in the run's folder is copied and the phase passes", func(t *testing.T) {
		reset(t)
		profile, said, exit := guest(t, "0", "one")
		if exit != "0" || fetched(profile) != "{\"passed\":true}\n" || !strings.HasPrefix(said, "NATIVE_DEDICATED internal/pluginhost TestWindowsVoiceQualification\n") {
			t.Errorf("exit %s, fetched %q:\n%s", exit, fetched(profile), said)
		}
	})
	t.Run("no receipt fails the phase", func(t *testing.T) {
		reset(t)
		profile, said, exit := guest(t, "0", "none")
		if exit != "1" || fetched(profile) != "" || !strings.Contains(said, "NATIVE_QUALIFICATION_NO_RECEIPT") {
			t.Errorf("exit %s, fetched %q:\n%s", exit, fetched(profile), said)
		}
	})
	t.Run("two receipts fail the phase", func(t *testing.T) {
		reset(t)
		profile, said, exit := guest(t, "0", "two")
		if exit != "1" || fetched(profile) != "" {
			t.Errorf("exit %s, fetched %q:\n%s", exit, fetched(profile), said)
		}
	})
	t.Run("a failed qualification's receipt still comes back, and the phase fails", func(t *testing.T) {
		reset(t)
		profile, said, exit := guest(t, "0", "failed")
		if exit != "1" || fetched(profile) == "" {
			t.Errorf("exit %s, fetched %q:\n%s", exit, fetched(profile), said)
		}
	})
	t.Run("a folder that is there already is refused before the test runs", func(t *testing.T) {
		reset(t)
		if err := os.MkdirAll(filepath.Join(m[1], "voice-qualification-old"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m[1], "voice-qualification-old", "qualification.json"), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		profile, said, exit := guest(t, "0", "one")
		if exit != "1" || fetched(profile) != "" || strings.Contains(said, "dedicated-part-ran") || !strings.Contains(said, "NATIVE_QUALIFICATION_REFUSED") {
			t.Errorf("exit %s, fetched %q:\n%s", exit, fetched(profile), said)
		}
	})
	t.Run("an earlier run's receipt is not left to be fetched", func(t *testing.T) {
		reset(t)
		profile, bin := t.TempDir(), t.TempDir()
		stale := filepath.Join(profile, name)
		if err := os.WriteFile(stale, []byte("{\"stale\":true}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		sh := exec.Command("sh", "-c", "(exit 0)\n"+block+"\necho EXIT=$?")
		sh.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin:/bin", "USERPROFILE=" + profile}
		got, _ := sh.CombinedOutput()
		if _, err := os.Stat(stale); err == nil || !strings.Contains(string(got), "EXIT=1") {
			t.Errorf("the earlier receipt is still there to be fetched:\n%s", got)
		}
	})
	// attempt A's valid receipt, left on the guest, is never attempt B's, at the same commit.
	t.Run("another attempt's receipt at the same commit does not stand in", func(t *testing.T) {
		reset(t)
		profile, _, exit := guest(t, "0", "one")
		if exit != "0" || fetched(profile) == "" {
			t.Fatalf("attempt A: exit %s", exit)
		}
		blockB := again[strings.Index(again, "rc=$?; q="):]
		blockB = blockB[:strings.Index(blockB, "(exit $rc)")+len("(exit $rc)")]
		nameB := copied.FindString(blockB)
		if nameB == "" || nameB == name {
			t.Fatalf("attempt B copies to %q, attempt A to %q", nameB, name)
		}
		said, exitB := guestIn(t, profile, blockB, "0", "none")
		b, _ := os.ReadFile(filepath.Join(profile, nameB))
		if exitB != "1" || len(b) != 0 || fetched(profile) == "" {
			t.Errorf("attempt B: exit %s, its receipt %q, A's still there %v:\n%s", exitB, b, fetched(profile) != "", said)
		}
	})
	t.Run("a failed suite keeps its own exit", func(t *testing.T) {
		reset(t)
		_, said, exit := guest(t, "3", "one")
		if exit != "3" {
			t.Errorf("exit %s:\n%s", exit, said)
		}
	})

	// On return: the receipt is fetched beside the log and native.log binds its sha256 to the commit; a run whose
	// receipt did not come back does not count, and its record says so. Run end to end against the stand-in host
	// (boundFixture), not read from the script's text.
	t.Run("a receipt that came back is bound to the commit in native.log", func(t *testing.T) {
		f := newBoundFixture(t)
		dir := t.TempDir()
		receipt := `{"verdict":"pass"}`
		code, out := f.runIn(t, "windows", dir, windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1",
			"AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence", "STUB_QUAL_RECEIPT="+receipt)
		if code != 0 || !strings.Contains(recordOf(t, dir), " exit=0 ") {
			t.Fatalf("exit=%d, want 0 recorded\n%s", code, out)
		}
		full := gitFull(t, f.repo)
		raw, err := os.ReadFile(filepath.Join(dir, "native.log"))
		if err != nil {
			t.Fatal(err)
		}
		want := "qualification host=windows commit=" + full + " sha256=" + fmt.Sprintf("%x", sha256.Sum256([]byte(receipt))) + " file=native-windows.qualification.json\n"
		if !strings.Contains(string(raw), want) {
			t.Errorf("native.log does not bind the receipt's digest to the commit (%q):\n%s", want, raw)
		}
	})
	t.Run("a receipt that did not come back makes the run unqualified, in its record too", func(t *testing.T) {
		f := newBoundFixture(t)
		dir := t.TempDir()
		code, out := f.runIn(t, "windows", dir, windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1",
			"AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence")
		// Unqualified (2), not a suite failure (1): the cut reruns known limitations only for a whole, bound
		// suite failure.
		if code != 2 || !strings.Contains(recordOf(t, dir), " exit=2 ") {
			t.Fatalf("exit=%d, want 2 recorded\n%s", code, out)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "native.log"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "qualification host=windows commit="+gitFull(t, f.repo)+" none\n") {
			t.Errorf("native.log does not say the receipt did not come back:\n%s", raw)
		}
	})

	t.Run("unset, no qualification lines", func(t *testing.T) {
		remote, _, _ := nativeRunDry(t, "windows")
		if strings.Contains(remote, "NATIVE_DEDICATED") || strings.Contains(remote, "qualification.json") {
			t.Errorf("the guest's script runs a qualification it was given no inputs for:\n%s", remote)
		}
	})
}
