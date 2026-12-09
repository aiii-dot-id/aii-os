package test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var absentPathNames = []string{
	"non" + "existent", "non-" + "existent", "does-not-" + "exist", "no" + "where", "not-" + "there",
	"no-" + "such[^/\"'`\\s)]*", "no" + "such[^/\"'`\\s)]*",
}

var absentPathRE = regexp.MustCompile("(^|[\"'`=:\\s(])/(" + strings.Join(absentPathNames, "|") + ")(/|[\"'`\\s)]|$)")

var absentPathAllowed = map[string][]string{
	"test/scopedecide/selftest.go": {
		"const selfScopeLog = `=== SCOPE sample (ok) log /" + "nowhere/sample.log ===",
		"=== SCOPE rest (ok) log /" + "nowhere/rest.log ===",
	},
	"test/scopedecide/weights/weights_test.go": {
		"const sampleScopeLog = `=== SCOPE sample (ok) log /" + "nowhere/sample.log ===",
		"=== SCOPE rest (ok) log /" + "nowhere/rest.log ===",
	},
	"internal/dashboard/shipped_icons_test.go": {
		`if code, _, _ := get(t, addr, "/no-` + `such-icon.png"); code != 404 {`,
		`t.Fatalf("GET /no-` + `such-icon.png = %d, want 404", code)`,
	},
}

func absentPathHits(rel string, src []byte) ([]int, error) {
	var hits []int
	sc := bufio.NewScanner(bytes.NewReader(src))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	n := 1
	for ; sc.Scan(); n++ {
		line := sc.Text()
		if !absentPathRE.MatchString(line) {
			continue
		}
		allowed := false
		for _, a := range absentPathAllowed[rel] {
			allowed = allowed || strings.TrimSpace(line) == a
		}
		if !allowed {
			hits = append(hits, n)
		}
	}
	if err := sc.Err(); err != nil {
		return hits, fmt.Errorf("%s: line %d could not be read: %w", rel, n, err)
	}
	return hits, nil
}

func absentPathGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
}

func absentPathGit(root string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = absentPathGitEnv()
	cmd.Stdin = stdin
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out, nil
}

func absentPathScan(root string) (findings []string, read int, err error) {
	list, err := absentPathGit(root, nil, "ls-files", "-z", "-s", "--", "*.go", "*.sh", "*.py")
	if err != nil {
		return nil, 0, err
	}
	type entry struct{ id, rel string }
	var entries []entry
	var ids bytes.Buffer
	for _, rec := range strings.Split(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		meta, rel, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, 0, fmt.Errorf("git ls-files -s gave %q", rec)
		}
		if f[0] != "100644" && f[0] != "100755" || strings.HasPrefix(rel, "docs/") {
			continue
		}
		entries = append(entries, entry{f[1], rel})
		ids.WriteString(f[1] + "\n")
	}
	if len(entries) == 0 {
		return nil, 0, nil
	}

	cmd := exec.Command("git", "-C", root, "cat-file", "--batch")
	cmd.Env = absentPathGitEnv()
	cmd.Stdin = &ids
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, err
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, fmt.Errorf("git cat-file: %v", err)
	}
	defer func() {
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return
		}
		if werr := cmd.Wait(); werr != nil {
			err = fmt.Errorf("git cat-file: %v: %s", werr, strings.TrimSpace(errOut.String()))
		}
	}()
	r := bufio.NewReader(pipe)
	for _, e := range entries {
		head, rerr := r.ReadString('\n')
		if rerr != nil {
			return findings, read, fmt.Errorf("git cat-file: %s: %v", e.rel, rerr)
		}
		f := strings.Fields(head)
		if len(f) != 3 || f[0] != e.id || f[1] != "blob" {
			return findings, read, fmt.Errorf("git cat-file gave %q for %s", strings.TrimSpace(head), e.rel)
		}
		size, serr := strconv.Atoi(f[2])
		if serr != nil || size < 0 {
			return findings, read, fmt.Errorf("git cat-file size %q for %s", f[2], e.rel)
		}
		src := make([]byte, size+1)
		if _, rerr := io.ReadFull(r, src); rerr != nil || src[size] != '\n' {
			return findings, read, fmt.Errorf("git cat-file: %s: a blob of %d bytes could not be read whole (%v)", e.rel, size, rerr)
		}
		read++
		hits, herr := absentPathHits(e.rel, src[:size])
		for _, n := range hits {
			findings = append(findings, fmt.Sprintf("%s:%d", e.rel, n))
		}
		if herr != nil {
			return findings, read, herr
		}
	}
	return findings, read, nil
}

// guard:tree
func TestNoTrackedLineNamesAFixedAbsentPath(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git: the guard reads what git tracks")
	}
	root := repoRoot(t)

	if _, err := os.Lstat(filepath.Join(root, ".git")); errors.Is(err, fs.ErrNotExist) {
		t.Skipf("checkout-only guard: %s has no .git, so this source archive is not scanned for fixed absent paths", root)
	} else if err != nil {
		t.Fatalf("%s/.git cannot be read: %v", root, err)
	}
	findings, read, err := absentPathScan(root)
	for _, f := range findings {
		t.Errorf("%s names a fixed path as absent; make it a name under the test's own temporary folder that is never created", f)
	}
	if err != nil {
		t.Fatal(err)
	}
	if read < 100 {
		t.Fatalf("the guard read %d tracked files; it is not reading the tree", read)
	}
}

func TestTheAbsentPathScanReadsTrackedRegularFilesAlone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	planted := `x := "` + "/non" + "existent" + `/thing"` + "\n"
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(repo string, args ...string) {
		t.Helper()
		if _, err := absentPathGit(repo, nil, append([]string{"-c", "user.name=t", "-c", "user.email=t@invalid", "-c", "commit.gpgsign=false"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}

	decoy := t.TempDir()
	write(filepath.Join(decoy, "decoy.go"), "package decoy\n")
	git(decoy, "init", "-q")
	git(decoy, "add", "decoy.go")
	git(decoy, "commit", "-q", "-m", "decoy")
	state := func() string {
		t.Helper()
		idx, err := os.ReadFile(filepath.Join(decoy, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		head, err := os.ReadFile(filepath.Join(decoy, ".git", "HEAD"))
		if err != nil {
			t.Fatal(err)
		}
		return string(idx) + "\x00" + string(head)
	}
	before := state()
	t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
	t.Setenv("GIT_WORK_TREE", decoy)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(decoy, ".git", "index"))

	repo := t.TempDir()
	outside := t.TempDir()
	write(filepath.Join(outside, "outside.go"), planted)
	write(filepath.Join(outside, "a.go"), planted)
	write(filepath.Join(repo, "clean.go"), "package p\n")
	write(filepath.Join(repo, "tracked.go"), planted)
	write(filepath.Join(repo, "sub", "a.go"), "package sub\n")
	if err := os.Symlink(filepath.Join(outside, "outside.go"), filepath.Join(repo, "link.go")); err != nil {
		t.Fatal(err)
	}
	git(repo, "init", "-q")
	git(repo, "add", "clean.go", "tracked.go", "link.go", "sub/a.go")

	write(filepath.Join(repo, "untracked.go"), planted)
	if err := os.RemoveAll(filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}
	findings, read, err := absentPathScan(repo)
	if err != nil || read != 3 || strings.Join(findings, " ") != "tracked.go:1" {
		t.Fatalf("the scan read %d blobs and found %v (%v); want clean.go, sub/a.go and tracked.go read and tracked.go:1 alone", read, findings, err)
	}
	if after := state(); after != before {
		t.Fatal("the decoy repository named in the caller's environment changed")
	}
	long := strings.Repeat("a", 5<<20) + "\n" + planted
	if _, err := absentPathHits("long.go", []byte(long)); err == nil {
		t.Fatal("a line too long to read ended the scan with no error")
	}
}

func TestTheAbsentPathGuardCatchesAPlantedLine(t *testing.T) {
	ne, nw := "/non"+"existent", "/no"+"where"
	for _, line := range []string{
		`a := New(&Config{Plugins: PluginsConfig{WorkerBinary: "` + ne + `/worker"}})`,
		"\t\"credential\":\"file:" + nw + "/token.json\"",
		`cmd.Env = append(os.Environ(), "AII=` + ne + `/aii")`,
		`{"run", "-host", "` + ne + `"},`,
		`cmd.Env = []string{"HOME=` + ne + `", "TMPDIR=` + ne + `"}`,
		`ls ` + ne + `/thing`,
		`x = "/no-` + `such-file"`,
	} {
		if hits, err := absentPathHits("planted.go", []byte(line+"\n")); err != nil || len(hits) != 1 {
			t.Errorf("a planted line was not caught: %q (%v)", line, hits)
		}
	}
	for _, line := range []string{
		`KeyPath: dir + "/missing-key"`,
		`if resp := get("/p/nosuch/README.md"); resp.StatusCode != http.StatusNotFound {`,
		`out.nowhere = await said(api.act('page.go', { to: '#` + nw + `' }));`,
		`// provider, degraded/absent status`,
		`name := filepath.Join(t.TempDir(), "absent", "worker")`,
		`location.hash = '#/projects` + ne + `-id';`,
	} {
		if hits, err := absentPathHits("kept.go", []byte(line+"\n")); err != nil || len(hits) != 0 {
			t.Errorf("a line that names no fixed absent path was refused: %q", line)
		}
	}
	allowed := absentPathAllowed["test/scopedecide/selftest.go"][0]
	if hits, err := absentPathHits("test/scopedecide/selftest.go", []byte(allowed+"\n")); err != nil || len(hits) != 0 {
		t.Errorf("the allowed fixture line was refused in its own file")
	}
	if hits, err := absentPathHits("test/elsewhere.sh", []byte(allowed+"\n")); err != nil || len(hits) != 1 {
		t.Errorf("the allowed fixture line was not caught in another file")
	}
}
