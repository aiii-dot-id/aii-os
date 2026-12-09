//go:build unix

package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type planRow struct {
	pkg, slug, regex string
	tops, reqs       int
}

var slugPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func parsePlan(raw []byte) ([]planRow, int, int, error) {
	if seamOn("plan-row-garbled") {
		raw = append(raw, []byte("./garbled\tslug\n")...)
	}
	var rows []planRow
	var tops, reqs int
	for i, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 5 {
			return nil, 0, 0, fmt.Errorf("row %d has %d fields, not 5: %q", i+1, len(f), line)
		}
		if !strings.HasPrefix(f[0], "./") || !slugPattern.MatchString(f[1]) || f[2] == "" {
			return nil, 0, 0, fmt.Errorf("row %d is not a package, a slug of [A-Za-z0-9_] and an expression: %q", i+1, line)
		}
		t, err1 := count(f[3])
		r, err2 := count(f[4])
		if err1 != nil || err2 != nil {
			return nil, 0, 0, fmt.Errorf("row %d: the counts %q and %q are not numbers", i+1, f[3], f[4])
		}
		rows = append(rows, planRow{f[0], f[1], f[2], t, r})
		tops += t
		reqs += r
	}
	if len(rows) == 0 || tops <= 0 || reqs <= 0 {
		return nil, 0, 0, fmt.Errorf("the totals are not three positive integers (%d packages, %d top-level, %d required)", len(rows), tops, reqs)
	}
	return rows, tops, reqs, nil
}

func count(s string) (int, error) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, errors.New("not a number")
	}
	return strconv.Atoi(s)
}

func unprivileged(args []string) int {
	sayAs = "unprivileged"
	fs := flag.NewFlagSet("unprivileged", flag.ContinueOnError)
	g := fs.String("go", "go", "the toolchain the gate resolved")
	manifest := fs.String("manifest", "", "the inventory of tests")
	verifier := fs.String("verifier", "", "test/unprivileged_verify.py")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *g == "" || *manifest == "" || *verifier == "" {
		usage()
	}
	if runtime.GOOS != "linux" {
		fmt.Println("unprivileged: the Linux ordinary-account stage runs on Linux only; nothing here to prove")
		return 0
	}
	if err := readSelf(); err != nil {
		say("%v", err)
		return 1
	}
	for _, f := range []struct{ what, path string }{{"manifest", *manifest}, {"verifier", *verifier}} {
		if fi, err := os.Stat(f.path); err != nil || !fi.Mode().IsRegular() {
			say("%s not found: %s", f.what, f.path)
			return 1
		}
	}
	if os.Geteuid() == 0 {
		if _, err := exec.LookPath("setpriv"); err != nil {
			say("setpriv is required when running as root")
			return 1
		}
	}
	ids, err := want()
	if err != nil {
		say("%v", err)
		return 1
	}
	s, err := makeStage("aiiu")
	if err != nil {
		say("%v", err)
		return 1
	}
	line, ok := s.unprivilegedRun(*g, *manifest, *verifier)
	if !s.finish(filepath.Join(s.path, "handover"), ids) || !ok {
		return 1
	}

	fmt.Println(line)
	return 0
}

func (s *stage) unprivilegedRun(g, manifest, verifier string) (string, bool) {
	self, err := s.selfCopy()
	if err != nil {
		say("%v", err)
		return "", false
	}
	for _, d := range []string{"bin", "raw", "json"} {
		if err := s.mkdir(d, 0o700); err != nil {
			say("%v", err)
			return "", false
		}
	}
	if err := s.makeHome(); err != nil {
		say("%v", err)
		return "", false
	}

	if err := s.open(); err != nil {
		say("%v", err)
		return "", false
	}
	for _, d := range []string{"bin", "raw", "json"} {
		if err := unix.Fchmodat(s.fd, d, 0o711, 0); err != nil {
			say("%s cannot be made 0711: %v", filepath.Join(s.path, d), err)
			return "", false
		}
	}
	if err := s.hand(); err != nil {
		say("%v", err)
		return "", false
	}

	var plan bytes.Buffer
	p := exec.Command("python3", "-I", "-B", verifier, "plan", manifest)
	p.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	p.Stdout, p.Stderr = &plan, os.Stderr
	planErr := p.Run()
	if err := s.writeFile("plan.tsv", plan.Bytes(), 0o600); err != nil {
		say("%v", err)
		return "", false
	}
	if planErr != nil {
		say("the plan from %s could not be made: %s", manifest, exitOf(planErr))
		return "", false
	}
	rows, wantTops, wantReqs, err := parsePlan(plan.Bytes())
	if err != nil {
		say("the plan from %s cannot be read: %v", manifest, err)
		return "", false
	}

	for _, r := range rows {
		if r.pkg == "./internal/app" {
			if err := s.stageAppFixture(); err != nil {
				say("%v", err)
				return "", false
			}
			break
		}
	}

	ids, err := want()
	if err != nil {
		say("%v", err)
		return "", false
	}
	home := filepath.Join(s.path, "home")
	var failures, pkgs, tops, reqs int
	for _, r := range rows {
		pkgs++
		tops += r.tops
		reqs += r.reqs
		var full bytes.Buffer
		list := exec.Command(g, "list", "-f", "{{.ImportPath}}", r.pkg)
		list.Stdout, list.Stderr = &full, os.Stderr
		if err := list.Run(); err != nil {
			say("FAIL %s: cannot resolve import path", r.pkg)
			failures++
			continue
		}
		bin := filepath.Join("bin", r.slug+".test")
		s.files = append(s.files, bin)
		build := exec.Command(g, "test", "-c", "-o", filepath.Join(s.path, bin), r.pkg)
		build.Stdout, build.Stderr = os.Stdout, os.Stderr
		if err := build.Run(); err != nil {
			say("FAIL %s: cannot compile test binary", r.pkg)
			failures++
			continue
		}
		if err := unix.Fchmodat(s.fd, bin, 0o755, 0); err != nil {
			say("FAIL %s: cannot compile test binary (%s cannot be made 0755: %v)", r.pkg, bin, err)
			failures++
			continue
		}
		cwd := home
		if r.pkg == "./internal/app" {
			cwd = filepath.Join(s.path, "tree", "internal", "app")
		}

		rawName := filepath.Join("raw", r.slug+".out")
		jsonName := filepath.Join("json", r.slug+".json")
		raw, err := s.createFile(rawName, 0o600)
		if err != nil {
			say("%v", err)
			return "", false
		}
		run := asWorker([]string{"HOME=" + home, "TMPDIR=" + home}, self, "enter-uid", ids, cwd, "--",
			filepath.Join(s.path, bin), "-test.v=test2json", "-test.count=1", "-test.run", r.regex)
		run.Stdout, run.Stderr = raw, raw
		binRC := exitCode(run.Run())
		if err := raw.Close(); err != nil {
			say("%s cannot be written: %v", filepath.Join(s.path, rawName), err)
			return "", false
		}
		in, err := s.openFile(rawName)
		if err != nil {
			say("%v", err)
			return "", false
		}
		js, err := s.createFile(jsonName, 0o600)
		if err != nil {
			in.Close()
			say("%v", err)
			return "", false
		}
		conv := exec.Command(g, "tool", "test2json", "-t", "-p", strings.TrimSpace(full.String()))
		conv.Stdin, conv.Stdout, conv.Stderr = in, js, os.Stderr
		jsonRC := exitCode(conv.Run())
		in.Close()
		if err := js.Close(); err != nil {
			say("%s cannot be written: %v", filepath.Join(s.path, jsonName), err)
			return "", false
		}
		v := exec.Command("python3", "-I", "-B", verifier, "verify", manifest, r.pkg, strconv.Itoa(binRC), strconv.Itoa(jsonRC),
			filepath.Join(s.path, rawName), filepath.Join(s.path, jsonName))
		v.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
		v.Stdout, v.Stderr = os.Stdout, os.Stderr
		if err := v.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "=== unprivileged failure raw output for %s (bin_rc=%d json_rc=%d) ===\n", r.pkg, binRC, jsonRC)
			if shown, err := s.openFile(rawName); err != nil {
				say("%s cannot be shown: %v", filepath.Join(s.path, rawName), err)
			} else {
				if _, err := io.Copy(os.Stderr, shown); err != nil {
					say("%s cannot be shown whole: %v", filepath.Join(s.path, rawName), err)
				}
				shown.Close()
			}
			failures++
		}
	}
	if failures != 0 {
		say("FAIL %d of %d packages failed", failures, pkgs)
		return "", false
	}
	if pkgs != len(rows) || tops != wantTops || reqs != wantReqs {
		say("FAIL processed %d/%d packages, %d/%d top-level, %d/%d required entries", pkgs, len(rows), tops, wantTops, reqs, wantReqs)
		return "", false
	}
	return fmt.Sprintf("unprivileged: PASS %d top-level tests / %d required entries across %d packages, 0 skipped", tops, reqs, pkgs), true
}

func (s *stage) stageAppFixture() error {
	const src = "internal/pluginworker/testdata/responder.wasm"
	fi, err := os.Lstat(src)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("missing required fixture %s", src)
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("failed to stage read-only fixture %s: %v", src, err)
	}
	dirs := []string{"tree", "tree/internal", "tree/internal/pluginworker", "tree/internal/pluginworker/testdata", "tree/internal/app"}
	for _, d := range dirs {
		if err := s.mkdir(d, 0o755); err != nil {
			return fmt.Errorf("failed to stage read-only fixture %s: %v", src, err)
		}
	}
	if err := s.writeFile("tree/"+src, raw, 0o444); err != nil {
		return fmt.Errorf("failed to stage read-only fixture %s: %v", src, err)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := unix.Fchmodat(s.fd, dirs[i], 0o555, 0); err != nil {
			return fmt.Errorf("failed to stage read-only fixture %s: %s cannot be made 0555: %v", src, dirs[i], err)
		}
	}
	return nil
}

func (s *stage) createFile(name string, mode uint32) (*os.File, error) {
	fd, err := unix.Openat(s.fd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be made: %v", filepath.Join(s.path, name), err)
	}
	s.files = append(s.files, name)
	return os.NewFile(uintptr(fd), filepath.Join(s.path, name)), nil
}

func (s *stage) openFile(name string) (*os.File, error) {
	fd, err := unix.Openat(s.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read: %v", filepath.Join(s.path, name), err)
	}
	return os.NewFile(uintptr(fd), filepath.Join(s.path, name)), nil
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() >= 0 {
		return ee.ExitCode()
	}
	return 1
}

func enterUID(args []string) int {
	if len(args) < 4 || args[2] != "--" {
		usage()
	}
	wantIDs, dir, cmd := args[0], args[1], args[3:]
	ids, err := readIDs()
	if err != nil {
		say("refused to run: the worker could not read its ids: %v", err)
		return 97
	}
	if v := seamValue("enter-uid"); v != "" {
		ids.uid, _ = strconv.Atoi(v)
		ids.euid = ids.uid
	}
	if v := seamValue("enter-euid"); v != "" {
		ids.euid, _ = strconv.Atoi(v)
	}
	if extra := seamValue("enter-group"); extra != "" {
		n, _ := strconv.Atoi(extra)
		ids.groups = append(ids.groups, n)
	}
	if ids.uid == 0 {
		say("refused to run with uid=0 (want %s)", wantIDs)
		return 97
	}
	if err := checkIDs(wantIDs, ids); err != nil {
		say("refused to run with uid=%d (want %s): %v", ids.uid, wantIDs, err)
		return 97
	}
	if err := os.Chdir(dir); err != nil {
		say("the worker could not enter %s: %v", dir, err)
		return 96
	}
	bin, err := exec.LookPath(cmd[0])
	if err != nil {
		say("%s cannot be found: %v", cmd[0], err)
		return 97
	}
	if err := syscall.Exec(bin, cmd, os.Environ()); err != nil {
		say("%s cannot be started: %v", cmd[0], err)
		return 97
	}
	return 0
}
