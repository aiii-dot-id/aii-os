package test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// runGuard returns the guard's exit code and output for HEAD against base.
func runGuard(t *testing.T, dir, base string) (int, string) {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "test", "no_silent_revert.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GATE_BASE="+base)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("running the guard: %v\n%s", err, out)
	}
	return code, string(out)
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func staleRepo(t *testing.T) (dir, base string) {
	t.Helper()
	dir = t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "shared.txt", "one\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	cut := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	// Their landing, on main.
	write(t, dir, "internal/theirs.go", strings.Repeat("// theirs\n", 60))
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "they land a file")
	base = strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	// A working directory still at the older base: no theirs.go in it.
	git(t, dir, "checkout", "-q", "-b", "mine", cut)
	write(t, dir, "mine.txt", "my work\n")

	// HEAD moves onto main; the directory is left as it was.
	git(t, dir, "reset", "-q", "--mixed", "main")

	// And now the fatal convenience.
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "my own unrelated change")
	return dir, base
}

// A LANDING THAT CARRIES SOMEONE ELSE'S FILE AWAY IS REFUSED.
func TestTheGuardRefusesALandingThatRemovesWorkItNeverWrote(t *testing.T) {
	dir, base := staleRepo(t)
	code, out := runGuard(t, dir, base)
	if code == 0 {
		t.Fatalf("the guard passed a landing that deleted a file it never wrote:\n%s", out)
	}
	if !strings.Contains(out, "internal/theirs.go") {
		t.Errorf("the refusal does not name the file that was taken away:\n%s", out)
	}
	if !strings.Contains(out, "git add -A") {
		t.Errorf("the refusal does not say what causes this, so the next reader has to guess:\n%s", out)
	}
}

// A REMOVAL YOU MEANT IS ALLOWED, because you said so. This is the
// whole asymmetry the check rests on: a deliberate removal is already
// worth a sentence, an accidental one never has one.
func TestTheGuardAllowsARemovalThatSaysSo(t *testing.T) {
	dir, base := staleRepo(t)
	git(t, dir, "commit", "-q", "--amend", "-m",
		"my own change, and internal/theirs.go is removed because it is dead")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Errorf("the guard refused a removal the commit message names:\n%s", out)
	}
}

// ORDINARY WORK IS NOT DISTURBED. A branch that only adds and edits has
// nothing to acknowledge, and must never be asked to.
func TestTheGuardIsQuietOnOrdinaryWork(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "a.go", "package a\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	git(t, dir, "checkout", "-q", "-b", "work")
	write(t, dir, "a.go", "package a\n\n"+strings.Repeat("// more\n", 80))
	write(t, dir, "b.go", "package a\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "add and extend")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Errorf("the guard fired on a branch that removed nothing:\n%s", out)
	}
}

// AND A RENAME IS A RENAME. Moving a file is not removing it, and a
// check that could not tell the difference would be turned off within
// a week.
func TestTheGuardDoesNotCallARenameARemoval(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "old.go", strings.Repeat("// content\n", 60))
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	git(t, dir, "checkout", "-q", "-b", "move")
	git(t, dir, "mv", "old.go", "new.go")
	git(t, dir, "commit", "-qm", "move it")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Errorf("the guard called a rename a removal:\n%s", out)
	}
}

// A COMMIT MESSAGE NAMING A DIFFERENT FILE WITH THE SAME BASENAME DOES NOT
// ACKNOWLEDGE DELETING THIS ONE. Neither does a super-path
// containing the deleted path as a suffix.
func TestTheGuardRefusesSameBasenameAndSuperPathAcknowledgements(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "internal/a/config.go", "package a\n")
	write(t, dir, "internal/b/config.go", strings.Repeat("// b\n", 40))
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	git(t, dir, "checkout", "-q", "-b", "work")
	if err := os.Remove(filepath.Join(dir, "internal/b/config.go")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "update internal/a/config.go settings")
	if code, out := runGuard(t, dir, base); code == 0 {
		t.Fatalf("the guard accepted same-basename mention internal/a/config.go as acknowledgement for deleting internal/b/config.go:\n%s", out)
	}

	git(t, dir, "commit", "-q", "--amend", "-m", "clean up vendor/internal/b/config.go copy")
	if code, out := runGuard(t, dir, base); code == 0 {
		t.Fatalf("the guard accepted super-path vendor/internal/b/config.go as acknowledgement for deleting internal/b/config.go:\n%s", out)
	}

	git(t, dir, "commit", "-q", "--amend", "-m", "remove internal/b/config.go.")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Fatalf("the guard refused an exact-path acknowledgement followed by sentence punctuation:\n%s", out)
	}
}

// PATHS CONTAINING SPACES ARE PRESERVED THROUGH ENUMERATION AND REQUIRE AN
// UNAMBIGUOUS EXACT ACKNOWLEDGEMENT FORM. Unquoted prose and
// longer quoted names fail; exact double-quoted, backticked, or ack-path lines
// pass.
func TestTheGuardPreservesFilenamesWithSpaces(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "docs/old notes.md", strings.Repeat("line\n", 30))
	write(t, dir, "archive/old notes.md", "keep\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	git(t, dir, "checkout", "-q", "-b", "drop-spaced")
	if err := os.Remove(filepath.Join(dir, "docs/old notes.md")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "init")
	for _, badMsg := range []string{
		"tidy archive/old notes.md in passing",
		"retire docs/old notes.md after moving content",
		`retire "docs/old notes.md extra" after moving content`,
		"retire `docs/old notes.md extra` after moving content",
		`retire "archive/old notes.md"`,
	} {
		git(t, dir, "commit", "-q", "--allow-empty", "--amend", "-m", badMsg)
		code, out := runGuard(t, dir, base)
		if code == 0 {
			t.Fatalf("the guard accepted %q as acknowledgement for deleting docs/old notes.md:\n%s", badMsg, out)
		}
		if !strings.Contains(out, `"docs/old notes.md"`) {
			t.Errorf("refusal did not print unambiguous quoted form for docs/old notes.md:\n%s", out)
		}
	}

	for _, goodMsg := range []string{
		`retire "docs/old notes.md" after moving content`,
		"retire `docs/old notes.md` after moving content",
		"retire spaced doc\n\nack-path: \"docs/old notes.md\"",
		"retire spaced doc\n\nack-path: docs/old notes.md",
	} {
		git(t, dir, "commit", "-q", "--amend", "-m", goodMsg)
		if code, out := runGuard(t, dir, base); code != 0 {
			t.Fatalf("the guard refused exact acknowledgement %q:\n%s", goodMsg, out)
		}
	}
}

// A LONGER PATHNAME USING SPECIAL FILENAME CHARACTERS OR QUOTED SPACES CANNOT
// ACKNOWLEDGE A SHORTER DELETED PATH.
func TestTheGuardRefusesLongerSpecialCharPathnameForShorterPath(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "docs/foo", strings.Repeat("line\n", 30))
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	git(t, dir, "checkout", "-q", "-b", "drop-short")
	if err := os.Remove(filepath.Join(dir, "docs/foo")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "init")
	for _, spoof := range []string{
		"remove docs/foo+1.md",
		"remove docs/foo@v2",
		"remove docs/foo(1).md",
		`remove "docs/foo (bar).md"`,
		"remove `docs/foo (bar).md`",
		"remove docs/foo.bak",
	} {
		git(t, dir, "commit", "-q", "--amend", "-m", spoof)
		if code, out := runGuard(t, dir, base); code == 0 {
			t.Fatalf("the guard accepted longer pathname %q as acknowledgement for deleting docs/foo:\n%s", spoof, out)
		}
	}

	git(t, dir, "commit", "-q", "--amend", "-m", "remove docs/foo.")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Fatalf("the guard refused exact plain acknowledgement for docs/foo:\n%s", out)
	}
}

// SPECIAL-CHAR, QUOTED, TABBED, BACKSLASH, AND NEWLINE FILENAMES ARE ENUMERATED
// AND COMPARED LOSSLESSLY ACROSS DELETION AND WHOLE-FILE RESTORATION.
func TestTheGuardHandlesQuotedEscapedAndTabFilenamesLosslessly(t *testing.T) {
	// Cross-platform special-char path (valid on Windows too).
	t.Run("plus_and_parens", func(t *testing.T) {
		dir := t.TempDir()
		git(t, dir, "init", "-q", "-b", "main")
		p := "docs/a+b (1).txt"
		oldBody := strings.Repeat("old line\n", 25)
		newBody := strings.Repeat("new line\n", 25)
		write(t, dir, p, oldBody)
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "v1")
		write(t, dir, p, newBody)
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "v2")
		base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

		git(t, dir, "checkout", "-q", "-b", "restore-special")
		write(t, dir, p, oldBody)
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "unrelated")
		if code, out := runGuard(t, dir, base); code == 0 {
			t.Fatalf("guard missed unacknowledged restoration of %q:\n%s", p, out)
		}
		git(t, dir, "commit", "-q", "--amend", "-m", "restore\n\nack-path: \"docs/a+b (1).txt\"")
		if code, out := runGuard(t, dir, base); code != 0 {
			t.Fatalf("guard refused exact ack-path for %q:\n%s", p, out)
		}
	})

	if runtime.GOOS == "windows" {
		return
	}

	t.Run("quotes_tabs_backslash_and_newline", func(t *testing.T) {
		dir := t.TempDir()
		git(t, dir, "init", "-q", "-b", "main")
		qPath := "docs/a \"quote\" b.txt"
		tPath := "docs/a\tb.txt"
		nlPath := "docs/line\nbreak.txt"
		oldBody := strings.Repeat("orig line\n", 25)
		newBody := strings.Repeat("next line\n", 25)
		write(t, dir, qPath, oldBody)
		write(t, dir, tPath, oldBody)
		write(t, dir, nlPath, oldBody)
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "v1")
		write(t, dir, qPath, newBody)
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "v2")
		base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

		// Restore qPath (equal size) and delete tPath and nlPath.
		git(t, dir, "checkout", "-q", "-b", "lossless-special")
		write(t, dir, qPath, oldBody)
		if err := os.Remove(filepath.Join(dir, tPath)); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, nlPath)); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "unrelated changes")
		code, out := runGuard(t, dir, base)
		if code == 0 {
			t.Fatalf("guard missed special-char deletion/restoration:\n%s", out)
		}
		for _, want := range []string{
			`"docs/a \"quote\" b.txt"`,
			`"docs/a\tb.txt"`,
			`"docs/line\nbreak.txt"`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("refusal missing expected unambiguous form %s:\n%s", want, out)
			}
		}

		// Longer ack-path does not match.
		git(t, dir, "commit", "-q", "--amend", "-m", "ack\n\nack-path: \"docs/a \\\"quote\\\" b.txt.old\"\nack-path: \"docs/a\\tb.txt.old\"\nack-path: \"docs/line\\nbreak.txt.old\"")
		if code, out := runGuard(t, dir, base); code == 0 {
			t.Fatalf("guard accepted longer ack-path forms:\n%s", out)
		}

		// Exact Git C-quoted ack-path forms satisfy all three.
		git(t, dir, "commit", "-q", "--amend", "-m", "deliberate changes\n\nack-path: \"docs/a \\\"quote\\\" b.txt\"\nack-path: \"docs/a\\tb.txt\"\nack-path: \"docs/line\\nbreak.txt\"")
		if code, out := runGuard(t, dir, base); code != 0 {
			t.Fatalf("guard refused exact ack-path forms for quoted/tab/newline paths:\n%s", out)
		}
	})
}

// AN INTERRUPTED OR CORRUPT ENUMERATION FAILS CLOSED AND PROPAGATES TO
// gate.sh / guards.sh.
func TestTheGuardFailsClosedOnInterruptedEnumeration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper test")
	}
	dir, base := staleRepo(t)
	// Amend so the landing would otherwise pass if enumeration silently dropped records.
	git(t, dir, "commit", "-q", "--amend", "-m", "remove internal/theirs.go deliberately")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Fatalf("baseline acknowledged landing failed unexpectedly:\n%s", out)
	}

	script, err := filepath.Abs(filepath.Join("..", "test", "no_silent_revert.sh"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("od_producer_failure_empty_and_partial", func(t *testing.T) {
		for _, mode := range []string{"empty", "partial"} {
			binDir := t.TempDir()
			body := "#!/bin/sh\nexit 7\n"
			if mode == "partial" {
				body = "#!/bin/sh\nprintf '3a 31 30 30'\nexit 7\n"
			}
			if err := os.WriteFile(filepath.Join(binDir, "od"), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GATE_BASE="+base, "PATH="+binDir+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("guard passed despite od failure (%s):\n%s", mode, out)
			}
		}
	})

	t.Run("truncated_unterminated_and_unexpected_header", func(t *testing.T) {
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name    string
			payload string
		}{
			{"unterminated_token", `printf ':100644 000000 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0000000000000000000000000000000000000000 D\0internal/theirs.go'`},
			{"unexpected_header", `printf 'GARBAGE HEADER\0internal/theirs.go\0'`},
		} {
			binDir := t.TempDir()
			fakeGit := "#!/bin/sh\ncase \" $* \" in\n  *\" diff -z -M --raw \"*) " + tc.payload + "; exit 0 ;;\nesac\nexec '" + realGit + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(fakeGit), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GATE_BASE="+base, "PATH="+binDir+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("guard passed on %s raw stream:\n%s", tc.name, out)
			}
		}
	})

	t.Run("malformed_numstat_counts", func(t *testing.T) {
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name    string
			payload string
		}{
			{"dash_and_decimal", `printf -- '-\t25\tinternal/theirs.go\0'`},
			{"decimal_and_dash", `printf -- '0\t-\tinternal/theirs.go\0'`},
			{"non_decimal_add", `printf -- 'abc\t25\tinternal/theirs.go\0'`},
			{"non_decimal_del", `printf -- '0\t2x\tinternal/theirs.go\0'`},
		} {
			binDir := t.TempDir()
			fakeGit := "#!/bin/sh\ncase \" $* \" in\n  *\" diff -z -M --numstat \"*) " + tc.payload + "; exit 0 ;;\nesac\nexec '" + realGit + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(fakeGit), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GATE_BASE="+base, "PATH="+binDir+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("guard accepted malformed numstat counts (%s):\n%s", tc.name, out)
			}
		}
	})

	t.Run("failure_reaches_gate_and_guards", func(t *testing.T) {
		gdir, gbase := staleRepo(t)
		git(t, gdir, "commit", "-q", "--amend", "-m", "remove internal/theirs.go deliberately")
		for _, name := range []string{"gate.sh", "gate-lock.sh", "toolchain.sh", "gate_space.py", "gate_space.json", "evidence-seal.sh", "guards.sh", "no_silent_revert.sh"} {
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			write(t, gdir, "test/"+name, string(raw))
			if err := os.Chmod(filepath.Join(gdir, "test", name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		binDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(binDir, "od"), []byte("#!/bin/sh\nexit 7\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "go"), []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo 'go version revertcheck-fixture'; fi\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "gofmt"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		evidence := t.TempDir()
		gateCmd := gateCommand(t, context.Background(), gdir, gateTmpParent(t), append(os.Environ(),
			"GATE_ONLY=revertcheck",
			"GATE_BASE="+gbase,
			"EVIDENCE_DIR="+evidence,
			"AII_GO="+filepath.Join(binDir, "go"),
			"PATH="+binDir+":"+os.Getenv("PATH"),
		))
		gateOut, gateErr := gateCmd.CombinedOutput()
		if gateErr == nil || !strings.Contains(string(gateOut), "GATE_RESULT_FAIL") {
			t.Fatalf("gate.sh revertcheck did not fail on od read error: err=%v\n%s", gateErr, gateOut)
		}

		guardsCmd := exec.Command("sh", "test/guards.sh")
		guardsCmd.Dir = gdir
		guardsCmd.Env = append(os.Environ(),
			"GATE_BASE="+gbase,
			"AII_GO="+filepath.Join(binDir, "go"),
			"PATH="+binDir+":"+os.Getenv("PATH"),
		)
		guardsOut, guardsErr := guardsCmd.CombinedOutput()
		if guardsErr == nil || !strings.Contains(string(guardsOut), "guards: FAIL revert check") {
			t.Fatalf("guards.sh did not fail on od read error: err=%v\n%s", guardsErr, guardsOut)
		}
	})
}

// AN EQUAL-SIZE EXACT WHOLE-FILE RESTORATION OF AN EARLIER VERSION ON BASE IS
// REFUSED UNLESS ACKNOWLEDGED BY EXACT PATH. An ordinary
// equal-size novel rewrite passes without acknowledgement.
func TestTheGuardRefusesUnacknowledgedEqualSizeWholeFileRestoration(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	oldBody := strings.Repeat("// original line\n", 30)
	newBody := strings.Repeat("// landed update\n", 30)
	novelBody := strings.Repeat("// brand new impl\n", 30)
	write(t, dir, "internal/theirs.go", oldBody)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "initial version")

	write(t, dir, "internal/theirs.go", newBody)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "they update internal/theirs.go")
	base := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))

	// Equal-size restoration (-30 +30) back to the pre-update blob.
	git(t, dir, "checkout", "-q", "-b", "restore-old")
	write(t, dir, "internal/theirs.go", oldBody)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "unrelated change")
	code, out := runGuard(t, dir, base)
	if code == 0 {
		t.Fatalf("the guard missed an unacknowledged equal-size whole-file restoration:\n%s", out)
	}
	if !strings.Contains(out, "internal/theirs.go") {
		t.Errorf("restoration refusal did not name internal/theirs.go:\n%s", out)
	}

	// Same-basename spoof does not satisfy the restoration check.
	git(t, dir, "commit", "-q", "--amend", "-m", "touch other/theirs.go")
	if code, out := runGuard(t, dir, base); code == 0 {
		t.Fatalf("the guard accepted same-basename mention for whole-file restoration:\n%s", out)
	}

	// Naming the exact path acknowledges the deliberate restoration.
	git(t, dir, "commit", "-q", "--amend", "-m", "revert internal/theirs.go back to initial version")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Fatalf("the guard refused acknowledged restoration of internal/theirs.go:\n%s", out)
	}

	// An equal-size novel edit (-30 +30 to a never-seen blob) needs no mention.
	git(t, dir, "checkout", "-q", "-b", "novel-rewrite", base)
	write(t, dir, "internal/theirs.go", novelBody)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "rewrite implementation cleanly")
	if code, out := runGuard(t, dir, base); code != 0 {
		t.Fatalf("the guard fired on an ordinary equal-size novel rewrite:\n%s", out)
	}
}
