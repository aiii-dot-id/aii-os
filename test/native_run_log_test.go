//go:build unix

package test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTheNativeLogIsReadOnlyAsABoundedRegularFile(t *testing.T) {
	for _, tool := range []string{"sh", "git", "tar", "mkfifo", "dd"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	repo := t.TempDir()
	put := func(rel, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"native-run.sh", "toolchain.sh", "native-judge.sh"} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		put("test/"+name, string(body), 0o755)
	}

	const stubLog = `stub_log() {
	case "${NATIVE_STUB:-}" in
		fifo) rm -f "$1" && mkfifo "$1" ;;
		big) dd if=/dev/zero of="$1" bs=1 count=1 seek=268435456 conv=notrunc 2>/dev/null ;;
	esac
}
`
	const whole = `echo 'go version go1.27.3 linux/amd64'
echo '{"Action":"pass","Package":"example/p","Test":"TestStub"}'
echo 'NATIVE_EXIT=0'
`
	put("test/native-suite.sh", "#!/bin/sh\n"+stubLog+whole+`stub_log "$EVIDENCE_DIR/native-linux.log"
if [ "${NATIVE_STUB:-}" = fails ]; then
	echo '{"Action":"skip","Package":"example/p","Test":"TestSkipped"}'
	exit 1
fi
exit 0
`, 0o755)
	gitEnv := append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CEILING_DIRECTORIES="+filepath.Dir(repo))
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = repo, gitEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	bin := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("win.invalid ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFixtureKeyNotARealKey000000000000000000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeGo := write("go", "#!/bin/sh\ncase \"$1 $2 $3\" in \"run ./test/nativeprebuilt build\") mkdir prebuilt && : > prebuilt/packages.txt && : > prebuilt/parts.txt && echo PREBUILT_MANIFEST_SHA256="+strings.Repeat("a", 64)+"; exit $? ;; \"run ./test/nativeprebuilt convert\") for a in \"$@\"; do p=${l:-}; l=$a; done; cp \"$p\" \"$l\"; exit $? ;; esac\nif [ \"${1:-}\" = version ]; then echo 'go version go1.27.3 linux/amd64'; fi\nif [ \"${1:-} ${2:-}\" = \"run ./test/skipreport\" ]; then echo 'SKIPREPORT_JUDGED fails=0 damaged=0'; fi\nexit 0\n")

	write("sshpass", "#!/bin/sh\n"+stubLog+`shift
tool=$1
sent="$TMPDIR/stub-sent"
mkdir -p "$sent" || exit 9
said() {
	sed -n 's/^echo "\(native invocation=[^"]*\)"$/\1/p' "$sent"/*.sh
	echo "native archive held sha256=$(sha256sum "$sent"/*.tgz | cut -c1-64)"
}
task() { sed -n 's/^\$name = "\(.*\)"$/\1/p' "$sent"/*.ps1 | tr -d '\r'; }
back=
for last in "$@"; do case "$last" in *:aii-native-*.out) back=1 ;; esac; done
if [ "$tool" = scp ] && [ -z "$back" ]; then
	[ "${NATIVE_LAUNCH:-}" != scp-fails ] || exit 1
	for a in "$@"; do case "$a" in *.sh | *.tgz | *.ps1) cp "$a" "$sent"/ ;; esac; done
	exit 0
fi
if [ "$tool" = scp ] && [ "${NATIVE_LAUNCH:-}" = partial-download ]; then
	echo 'go version go1.27.3 linux/amd64' > "$last"
	exit 1
fi
case "$tool" in
	scp) { said; `+strings.ReplaceAll(strings.TrimSuffix(whole, "\n"), "\n", "; ")+`; echo 'native session=1 interactive=True'; } > "$last"; stub_log "$last" ;;
	ssh)
		case "$last" in
			mkdir\ aii-native-*) ;;
			*Remove-Item* | *"rm -rf "*) echo "NATIVE_STAGE_REMOVED $(printf '%s' "$last" | grep -o 'aii-native-[0-9a-f]*-[0-9a-f]*' | head -n 1)" ;;
			powershell*) [ "${NATIVE_LAUNCH:-}" = not-started ] || { echo "NATIVE_STARTED task=$(task)"; echo "NATIVE_TASK_ENDED task=$(task) result=0"; } ;;
			*) said; `+strings.ReplaceAll(strings.TrimSuffix(whole, "\n"), "\n", "; ")+`; stub_log "$EVIDENCE_DIR/native-mac.log" ;;
		esac ;;
esac
exit 0
`)

	run := func(t *testing.T, host, stub, ev string, before func(log string), extra ...string) (int, string, string) {
		t.Helper()
		if ev == "" {
			ev = t.TempDir()
		}
		if before != nil {
			before(filepath.Join(ev, "native-"+host+".log"))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "test/native-run.sh", host, ev)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "AII_GO="+fakeGo,
			"TMPDIR="+t.TempDir(), "EVIDENCE_DIR="+ev, "NATIVE_STUB="+stub, "GIT_CEILING_DIRECTORIES="+filepath.Dir(repo),
			"MAC_STUDIO_HOST=mac.invalid", "MAC_STUDIO_USERNAME=u", "MAC_STUDIO_PASSWORD=p",
			"WINDOWS_VM_HOST=win.invalid", "WINDOWS_VM_USERNAME=u", "WINDOWS_VM_PASSWORD=p", "AII_NATIVE_KNOWN_HOSTS="+knownHosts,
			"AII_WINDOWS_VOICE_FIXTURE=", "AII_WINDOWS_VOICE_EVIDENCE=", "AII_WINDOWS_NATIVE_JOBS=", "AII_WINDOWS_NATIVE_P=")
		cmd.Env = append(cmd.Env, extra...)

		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("native-run.sh %s was held past its deadline:\n%s", host, out)
		}
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		record, _ := os.ReadFile(filepath.Join(ev, "native.log"))
		return code, string(out), string(record)
	}
	const notHeld = "is not a regular file of at most 268435456 bytes that this account may read: the run could not be judged"

	listing := func(t *testing.T, dir string) map[string]string {
		t.Helper()
		got := map[string]string{}
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			switch {
			case d.Type().IsRegular():
				raw, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				got[rel] = fmt.Sprintf("file %x", sha256.Sum256(raw))
			case d.Type()&fs.ModeSymlink != 0:
				target, err := os.Readlink(p)
				if err != nil {
					return err
				}
				got[rel] = "link " + target
			default:
				got[rel] = d.Type().String()
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	same := func(a, b map[string]string) bool { return fmt.Sprint(a) == fmt.Sprint(b) }

	atTheName := map[string]func(log string){
		"an earlier run's log": func(log string) {
			if err := os.WriteFile(log, []byte(strings.Repeat(`{"Action":"skip","Package":"example/p","Test":"TestStale"}`+"\n", 3)), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a link to nothing": func(log string) {
			if err := os.Symlink(log+".gone", log); err != nil {
				t.Fatal(err)
			}
		},
		"a folder": func(log string) {
			if err := os.Mkdir(log, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"a named pipe": func(log string) {
			if err := syscall.Mkfifo(log, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}

	refuses := func(t *testing.T, host, ev string, extra ...string) {
		t.Helper()
		before := listing(t, ev)
		code, out, _ := run(t, host, "", ev, nil, extra...)
		if after := listing(t, ev); !same(before, after) {
			t.Errorf("exit %d, and the folder changed:\nbefore %v\nafter  %v", code, before, after)
		}
		if code != 2 || !strings.Contains(out, "something is at") {
			t.Fatalf("exit %d, want 2 refusing the name:\n%s", code, out)
		}
	}
	for _, host := range []string{"linux", "mac", "windows"} {
		for name, plant := range atTheName {
			t.Run(host+": "+name+" at the log's name refuses", func(t *testing.T) {
				ev := t.TempDir()
				plant(filepath.Join(ev, "native-"+host+".log"))
				if err := os.WriteFile(filepath.Join(ev, "native.log"), []byte("native host="+host+" exit=0 log=native-"+host+".log\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				refuses(t, host, ev)
			})
		}
	}

	for _, c := range []struct{ host, launch string }{{"mac", "scp-fails"}, {"windows", "scp-fails"}, {"windows", "not-started"}} {
		t.Run(c.host+": a launcher that fails ("+c.launch+") records log=none", func(t *testing.T) {
			code, out, record := run(t, c.host, "", "", nil, "NATIVE_LAUNCH="+c.launch)
			if code != 2 || !strings.Contains(record, " exit=2 skipped= started=") || !strings.HasSuffix(record, " log=none\n") || strings.Contains(record, "session=") {
				t.Fatalf("exit %d, record %q, want 2 and log=none with no count or session:\n%s", code, record, out)
			}
		})
	}
	t.Run("windows: a download that writes part of the log and fails", func(t *testing.T) {
		ev := t.TempDir()
		code, out, _ := run(t, "windows", "", ev, nil, "NATIVE_LAUNCH=partial-download")
		if code != 2 {
			t.Fatalf("exit %d, want 2:\n%s", code, out)
		}
		if _, err := os.Lstat(filepath.Join(ev, "native-windows.log")); err != nil {
			t.Fatalf("the part the download wrote is not at the log's name: %v", err)
		}

		refuses(t, "windows", ev)
	})
	t.Run("linux: a suite that writes a whole log and exits 1", func(t *testing.T) {
		ev := t.TempDir()
		code, out, record := run(t, "linux", "fails", ev, nil)
		if code != 1 || !strings.Contains(record, " exit=1 skipped=1 ") || !strings.HasSuffix(record, " log=native-linux.log\n") {
			t.Fatalf("exit %d, record %q, want 1 naming its log with its count:\n%s", code, record, out)
		}
		if fi, err := os.Lstat(filepath.Join(ev, "native-linux.log")); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("the log is not at its name: %v %v", fi, err)
		}
	})
	for _, host := range []string{"linux", "mac", "windows"} {
		t.Run(host+": a whole log passes", func(t *testing.T) {
			if code, out, record := run(t, host, "", "", nil); code != 0 || !strings.Contains(record, "exit=0") {
				t.Fatalf("exit %d, record %q:\n%s", code, record, out)
			}
		})
		t.Run(host+": a named pipe left in the log's place", func(t *testing.T) {
			code, out, record := run(t, host, "fifo", "", nil)
			if code != 2 || !strings.Contains(out, notHeld) || !strings.Contains(record, "exit=2") {
				t.Fatalf("exit %d, record %q, want 2 refusing the log unread:\n%s", code, record, out)
			}
		})
		t.Run(host+": a log larger than the report reads", func(t *testing.T) {
			code, out, record := run(t, host, "big", "", nil)
			if code != 2 || !strings.Contains(out, notHeld) || !strings.Contains(record, "exit=2 skipped= ") {
				t.Fatalf("exit %d, record %q, want 2 refusing the log unread:\n%s", code, record, out)
			}
		})
	}
}
