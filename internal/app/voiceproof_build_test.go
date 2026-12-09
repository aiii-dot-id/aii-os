package app

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var sdkPinPath = filepath.Join("..", "..", "test", "sdk-compat.rev")

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func ownGitEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(strings.ToUpper(strings.SplitN(kv, "=", 2)[0]), "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

func gitIn(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = ownGitEnv()
	return cmd
}

func buildVoiceSkel(kit, pinPath, out string) (string, error) {
	raw, err := os.ReadFile(pinPath)
	if err != nil {
		return "", fmt.Errorf("the SDK pin %s could not be read: %w", pinPath, err)
	}
	pin := strings.TrimSpace(string(raw))
	if !fullCommit.MatchString(pin) {
		return "", fmt.Errorf("the SDK pin %s must hold one full commit id, not %q", pinPath, pin)
	}
	if o, err := gitIn(kit, "cat-file", "-e", pin+"^{commit}").CombinedOutput(); err != nil {
		return "", fmt.Errorf("the SDK checkout %s does not hold the pinned commit %s: %v %s", kit, pin, err, bytes.TrimSpace(o))
	}
	dir, err := os.MkdirTemp("", "voice-skel-src-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	archive := filepath.Join(dir, "src.tar")
	if o, err := gitIn(kit, "archive", "--format=tar", "-o", archive, pin).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git archive of %s in %s: %v %s", pin, kit, err, bytes.TrimSpace(o))
	}
	src := filepath.Join(dir, "src")
	if err := extractTree(archive, src); err != nil {
		return "", fmt.Errorf("the archive of %s could not be extracted: %w", pin, err)
	}
	build := exec.Command("go", "build", "-o", out, "./examples/voice-skel/")
	build.Dir = src
	build.Env = append(os.Environ(), "GOFLAGS=-buildvcs=false", "CGO_ENABLED=0", "GOPROXY=off", "GOTOOLCHAIN=local", "GOWORK=off")
	if o, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build the SDK engine from %s at %s: %v\n%s", kit, pin, err, o)
	}
	return pin, nil
}

func extractTree(archive, dst string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.Mkdir(dst, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("the archive names %q, outside its folder", h.Name)
		}
		p := filepath.Join(dst, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			w, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(w, tr); err != nil {
				w.Close()
				return err
			}
			if err := w.Close(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("the archive holds %q, which is neither a file nor a folder", h.Name)
		}
	}
}

func voiceFixtureSDK(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git to make the fixture SDK repository")
	}
	repo := filepath.Join(t.TempDir(), "aii-plugin-sdk")
	if err := os.MkdirAll(filepath.Join(repo, "examples", "voice-skel"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		cmd.Env = ownGitEnv("GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
		o, err := cmd.CombinedOutput()
		if err != nil {

			t.Fatalf("git %v: %v\n%s\n(%s, by the same environment)", args, err, o, gitSelection(repo, cmd.Env))
		}
		return strings.TrimSpace(string(o))
	}
	write("go.mod", "module example.com/fixture-sdk\n\ngo 1.21\n")
	write(filepath.Join("examples", "voice-skel", "main.go"), "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"PINNED\") }\n")
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "the pinned commit")
	pinned := git("rev-parse", "HEAD")
	git("rm", "-q", filepath.Join("examples", "voice-skel", "main.go"))
	git("commit", "-q", "-m", "a later commit, checked out, without the engine")
	return repo, pinned
}

var exeSuffix = map[bool]string{true: ".exe", false: ""}[runtime.GOOS == "windows"]

func gitSelection(dir string, env []string) string {
	where := exec.Command("git", "rev-parse", "--absolute-git-dir", "--show-toplevel")
	where.Dir, where.Env = dir, env
	var out, errOut bytes.Buffer
	where.Stdout, where.Stderr = &out, &errOut
	if err := where.Run(); err != nil {
		return fmt.Sprintf("selection unknown (git rev-parse: %v)", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 || lines[0] == "" || lines[1] == "" {
		return fmt.Sprintf("selection unknown (git rev-parse gave %d lines)", len(lines))
	}
	return fmt.Sprintf("selected git dir %q, selected work tree %q", lines[0], lines[1])
}

func writePin(t *testing.T, rev string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sdk-compat.rev")
	if err := os.WriteFile(p, []byte(rev+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTheVoiceEngineIsBuiltFromThePinnedCommit(t *testing.T) {
	repo, pinned := voiceFixtureSDK(t)
	out := filepath.Join(t.TempDir(), "voice-skel"+exeSuffix)
	got, err := buildVoiceSkel(repo, writePin(t, pinned), out)
	if err != nil {
		t.Fatalf("the engine was not built from the pinned commit %s: %v", pinned, err)
	}
	if got != pinned {
		t.Fatalf("the build reports commit %q, not the pin %s", got, pinned)
	}
	said, err := exec.Command(out).Output()
	if err != nil || strings.TrimSpace(string(said)) != "PINNED" {
		t.Fatalf("the built engine says %q (%v), not PINNED", said, err)
	}
}

func TestTheVoiceEngineRefusesAPinItsCheckoutLacks(t *testing.T) {
	repo, _ := voiceFixtureSDK(t)
	for name, rev := range map[string]string{
		"a commit the checkout lacks": "0123456789abcdef0123456789abcdef01234567",
		"not a commit id":             "main",
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "voice-skel"+exeSuffix)
			if _, err := buildVoiceSkel(repo, writePin(t, rev), out); err == nil || !strings.Contains(err.Error(), rev) {
				t.Fatalf("a pin of %q was not refused by name: %v", rev, err)
			}
			if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("an engine was built in spite of the pin %q, or its place could not be read: %v", rev, err)
			}
		})
	}
}

func TestTheFixtureAndTheBuildLeaveACallersRepositoryAlone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}

	noRepoVars := func(extra ...string) []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(strings.ToUpper(strings.SplitN(kv, "=", 2)[0]), "GIT_") {
				continue
			}
			env = append(env, kv)
		}
		return append(env, extra...)
	}
	outer := filepath.Join(t.TempDir(), "outer")
	if err := os.MkdirAll(outer, 0o755); err != nil {
		t.Fatal(err)
	}
	og := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=outer", "-c", "user.email=outer@invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = outer
		cmd.Env = noRepoVars("GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
		o, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("outer git %v: %v\n%s", args, err, o)
		}
		return string(o)
	}
	if err := os.WriteFile(filepath.Join(outer, "kept.txt"), []byte("the caller's file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	og("init", "-q")
	og("add", "-A")
	og("commit", "-q", "-m", "the caller's commit")

	store := filepath.Join(t.TempDir(), "objects")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}

	storeEmpty := func(when string) {
		entries, err := os.ReadDir(store)
		if err != nil {
			t.Fatalf("%s, the outside object store %s cannot be read: %v", when, store, err)
		}
		if len(entries) != 0 {
			t.Fatalf("%s, the outside object store %s holds %d entries, not none", when, store, len(entries))
		}
	}
	state := func() string {
		idx, err := os.ReadFile(filepath.Join(outer, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		kept, err := os.ReadFile(filepath.Join(outer, "kept.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return og("rev-parse", "HEAD") + og("ls-files", "-s") + og("rev-list", "--all") + string(idx) + "\nkept.txt:\n" + string(kept)
	}
	before := state()
	storeEmpty("before the fixture")

	name := func(n string) string {
		if runtime.GOOS == "windows" {
			return "Git_" + n[len("GIT_"):]
		}
		return n
	}
	set := map[string]string{
		name("GIT_DIR"):              filepath.Join(outer, ".git"),
		name("GIT_WORK_TREE"):        outer,
		name("GIT_INDEX_FILE"):       filepath.Join(outer, ".git", "index"),
		name("GIT_OBJECT_DIRECTORY"): store,
	}
	for k, v := range set {
		t.Setenv(k, v)
	}
	repo, pinned := voiceFixtureSDK(t)
	out := filepath.Join(t.TempDir(), "voice-skel"+exeSuffix)
	got, err := buildVoiceSkel(repo, writePin(t, pinned), out)
	if err != nil || got != pinned {
		t.Fatalf("with a caller's repository named in the environment the engine was not built from the pin %s: %q, %v", pinned, got, err)
	}
	count := exec.Command("git", "-C", repo, "rev-list", "--count", "HEAD")
	count.Env = noRepoVars()
	if n, err := count.Output(); err != nil || strings.TrimSpace(string(n)) != "2" {
		t.Fatalf("the fixture repository holds %q commits (%v), not 2", n, err)
	}
	for k := range set {
		os.Unsetenv(k)
	}
	storeEmpty("after the fixture and the build")
	if after := state(); after != before {
		t.Fatalf("the caller's repository changed under the fixture and the build:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestTheVoiceProofsGitReadsNoInheritedCommandLineConfiguration(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}

	noGit := func(extra ...string) []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(strings.ToUpper(strings.SplitN(kv, "=", 2)[0]), "GIT_") {
				continue
			}
			env = append(env, kv)
		}
		return append(env, extra...)
	}

	repo := filepath.Join(t.TempDir(), "aii-plugin-sdk")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	init := exec.Command("git", "init", "-q")
	init.Dir, init.Env = repo, noGit("GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	if o, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, o)
	}
	const key, value = "aiiproof.marker", "planted-by-the-caller"

	read := func(cmd *exec.Cmd) (out, errOut string, rc int, err error) {
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		if err = cmd.Run(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				return o.String(), e.String(), -1, err
			}
			return o.String(), e.String(), exit.ExitCode(), nil
		}
		return o.String(), e.String(), 0, nil
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	if out, errOut, rc, err := read(gitIn(repo, "config", "--get", key)); err != nil || rc != 1 || out != "" || errOut != "" {
		t.Fatalf("BASELINE: before anything was planted, the build's git (gitIn) did not end 1 with nothing printed: exit %d, %v, stdout %q, stderr %q", rc, err, out, errOut)
	}

	name := func(n string) string {
		if runtime.GOOS == "windows" {
			return "Git_" + n[len("GIT_"):]
		}
		return n
	}
	t.Setenv(name("GIT_CONFIG_COUNT"), "1")
	t.Setenv(name("GIT_CONFIG_KEY_0"), key)
	t.Setenv(name("GIT_CONFIG_VALUE_0"), value)
	plain := exec.Command("git", "-C", repo, "config", "--get", key)
	plain.Env = os.Environ()
	out, errOut, rc, err := read(plain)
	if err != nil || rc != 0 || out != value+"\n" {
		t.Fatalf("PRECONDITION: a plain child git, given the inherited environment, did not read the planted setting back: exit %d, %v, stdout %q, stderr %q", rc, err, out, errOut)
	}
	out, errOut, rc, err = read(gitIn(repo, "config", "--get", key))
	switch {
	case err == nil && rc == 1 && out == "" && errOut == "":
	case err == nil && rc == 0 && out == value+"\n":
		t.Fatalf("INHERITED CONFIGURATION READ: the build's git (gitIn) read the caller's command-line setting %s as %q", key, value)
	default:
		t.Fatalf("UNEXPECTED: the build's git (gitIn) ended neither 1 with nothing printed nor 0 with the planted value: exit %d, %v, stdout %q, stderr %q", rc, err, out, errOut)
	}
}

func TestGitSelectionIsQuotedAndUnknownWhenUnread(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := filepath.Join(t.TempDir(), "a dir with spaces", "aii-plugin-sdk")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	noGit := func(extra ...string) []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(strings.ToUpper(strings.SplitN(kv, "=", 2)[0]), "GIT_") {
				continue
			}
			env = append(env, kv)
		}
		return append(env, extra...)
	}
	env := noGit("GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	init := exec.Command("git", "init", "-q")
	init.Dir, init.Env = repo, env
	if o, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, o)
	}
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("selected git dir %q, selected work tree %q", filepath.ToSlash(filepath.Join(real, ".git")), filepath.ToSlash(real))
	if got := gitSelection(repo, env); got != want {
		t.Fatalf("for a repository under a path with spaces: %s\nwant %s", got, want)
	}
	plausible := filepath.Join(t.TempDir(), "outer", ".git")
	got := gitSelection(t.TempDir(), noGit("GIT_DIR="+plausible))
	if !strings.HasPrefix(got, "selection unknown") || strings.Contains(got, "selected git dir") {
		t.Fatalf("a failed query naming %s was read as a selection: %s", plausible, got)
	}
}
