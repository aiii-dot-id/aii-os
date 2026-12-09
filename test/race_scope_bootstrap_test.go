package test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTheRunnersOwnGoFollowsTheResolversRule(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	sd := os.Getenv("AII_SCOPEDECIDE")
	realGo, err := exec.LookPath("go")
	if sd == "" || err != nil {
		t.Skip("no built scopedecide or no go")
	}
	source, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}

	const start = "\tsd_go=${AII_GO:-}\n"
	const end = "\tscopedecide() { (cd \"$repo_root\" && \"$sd_go\" run ./test/scopedecide \"$@\"); }\n"
	const point = "\ncase \"$scope\" in\n\treference)"
	i := strings.Index(string(source), start)
	j := strings.Index(string(source), end)
	if i < 0 || j < i || !strings.Contains(string(source)[i:j], "/opt/go-current/bin/go") || strings.Count(string(source), point) != 1 {
		t.Fatal("the control could not be made: the runner no longer has the lines it changes")
	}
	withScope := strings.Replace(string(source), point, "\ncase \"$scope\" in\n fixture-ok) echo 'race scope fixture-ok: PASS'; exit 0 ;;\n\treference)", 1)

	var lastRoot string
	run := func(t *testing.T, preferred string) (out, calls string, err error) {
		root := t.TempDir()
		lastRoot = root
		for _, dir := range []string{"test", "build scratch", "path", "preferred"} {
			if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		record := filepath.Join(root, "calls")
		standIn := func(tag, at string) {
			script := "#!/bin/sh\nprintf '%s %s\\n' " + tag + " \"$*\" >> '" + record + "'\n" +
				"if [ \"$1\" = run ] && [ \"$2\" = ./test/scopedecide ]; then shift 2; exec '" + sd + "' \"$@\"; fi\n" +
				"if [ \"$1\" = build ] && [ \"$2\" = -o ] && [ \"$4\" = ./test/scopedecide ]; then cp '" + sd + "' \"$3\" && chmod 755 \"$3\"; exit $?; fi\n" +
				"exec '" + realGo + "' \"$@\"\n"
			if err := os.WriteFile(at, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		standIn("path", filepath.Join(root, "path", "go"))
		standIn("preferred", filepath.Join(root, "preferred", "go"))

		if err := os.Mkdir(filepath.Join(root, "other"), 0o700); err != nil {
			t.Fatal(err)
		}
		standIn("other", filepath.Join(root, "other", "go"))
		switching := filepath.Join(root, "preferred", "switching-go")
		link := filepath.Join(root, "link")

		script := "#!/bin/sh\nif [ ! -e '" + filepath.Join(root, "switched") + "' ]; then ln -sfn '" + filepath.Join(root, "other", "go") + "' '" + link + "' || exit 97; : > '" + filepath.Join(root, "switched") + "' || exit 97; fi\nexec '" + filepath.Join(root, "preferred", "go") + "' \"$@\"\n"
		if err := os.WriteFile(switching, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(switching, link); err != nil {
			t.Fatal(err)
		}
		plain := filepath.Join(root, "plain")
		if err := os.WriteFile(plain, []byte("not a program\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "dangling")); err != nil {
			t.Fatal(err)
		}
		planted := filepath.Join(root, preferred)
		if strings.ContainsAny(planted, " \t\n'") {
			t.Skip("the planted name must be one shell word")
		}
		a := strings.Index(withScope, start)
		b := strings.Index(withScope, end)
		text := withScope[:a] + strings.ReplaceAll(withScope[a:b], "/opt/go-current/bin/go", planted) + withScope[b:]
		if err := os.WriteFile(filepath.Join(root, "test", "run_race_scope.sh"), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "test", "run_race_scope.sh"), "fixture-ok")
		cmd.Dir = root
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "AII_SCOPEDECIDE=") && !strings.HasPrefix(kv, "AII_GO=") && !strings.HasPrefix(kv, "PATH=") && !strings.HasPrefix(kv, "TMPDIR=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "PATH="+filepath.Join(root, "path")+string(os.PathListSeparator)+os.Getenv("PATH"),
			"TMPDIR="+filepath.Join(root, "build scratch"))
		raw, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("the runner did not end:\n%s", raw)
		}
		got, rerr := os.ReadFile(record)
		if rerr != nil && !os.IsNotExist(rerr) {
			t.Fatal(rerr)
		}
		return string(raw), string(got), err
	}
	t.Run("nothing at the preferred name: the go on PATH", func(t *testing.T) {
		out, calls, err := run(t, filepath.Join("absent", "bin", "go"))
		if err != nil || !strings.Contains(out, "race scope fixture-ok: PASS") || !strings.Contains(calls, "path run ./test/scopedecide") || strings.Contains(calls, "preferred ") {
			t.Fatalf("with nothing at the preferred name: %v, want the go on PATH started and a PASS:\ncalls:\n%s\n%s", err, calls, out)
		}
	})
	t.Run("an executable preferred go: that go", func(t *testing.T) {
		out, calls, err := run(t, filepath.Join("preferred", "go"))
		if err != nil || !strings.Contains(out, "race scope fixture-ok: PASS") || !strings.Contains(calls, "preferred run ./test/scopedecide") || strings.Contains(calls, "path run") {
			t.Fatalf("with an executable preferred go: %v, want it started and a PASS:\ncalls:\n%s\n%s", err, calls, out)
		}
	})
	t.Run("a link switched after the first call: that first go throughout", func(t *testing.T) {
		out, calls, err := run(t, "link")
		if err != nil || !strings.Contains(out, "race scope fixture-ok: PASS") || !strings.Contains(calls, "preferred run ./test/scopedecide") ||
			!strings.Contains(calls, "preferred build -o") || strings.Contains(calls, "other ") || strings.Contains(calls, "path ") {
			t.Fatalf("with the preferred link switched after its first call: %v, want every call to the first go and a PASS:\ncalls:\n%s\n%s", err, calls, out)
		}

		if to, err := os.Readlink(filepath.Join(lastRoot, "link")); err != nil || to != filepath.Join(lastRoot, "other", "go") {
			t.Fatalf("the link was not switched to the other go: %q %v", to, err)
		}
	})
	for _, c := range []struct{ name, preferred, msg string }{
		{"a preferred go that is not executable", "plain", "does not resolve to an executable file"},
		{"a dangling link", "dangling", "does not resolve to an executable file"},
		{"a name below a file", filepath.Join("plain", "go"), "cannot be read"},
	} {
		t.Run(c.name+": refused, no go started", func(t *testing.T) {
			out, calls, err := run(t, c.preferred)
			if err == nil || !strings.Contains(out, c.msg) || calls != "" || strings.Contains(out, ": PASS") {
				t.Fatalf("with %s: %v, want a refusal saying %q and no go started:\ncalls:\n%s\n%s", c.name, err, c.msg, calls, out)
			}
		})
	}
}
