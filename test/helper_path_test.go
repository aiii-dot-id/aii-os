//go:build unix

package test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTheGateRefusesAHelperNotNamedByItsAbsolutePath(t *testing.T) {
	for _, tool := range []string{"sh", "git", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	base := t.TempDir()
	root, state := filepath.Join(base, "repo"), filepath.Join(base, "state")
	for _, d := range []string{root, state} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"gate.sh", "gate-lock.sh", "toolchain.sh", "gate_space.py", "gate_space.json", "evidence-seal.sh"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		write(t, root, "test/"+name, string(raw))
		if err := os.Chmod(filepath.Join(root, "test", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	markers := filepath.Join(base, "markers")
	if err := os.Mkdir(markers, 0o755); err != nil {
		t.Fatal(err)
	}

	goStandIn := "#!/bin/sh\nif [ \"$1\" = version ]; then echo 'go version path-fixture'; exit 0; fi\n: > " + shellQuote(filepath.Join(markers, "go")) + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(state, "go"), []byte(goStandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	onPath := filepath.Join(base, "bin")
	if err := os.Mkdir(onPath, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "fixture")

	for _, helper := range []string{"AII_GATETMP", "AII_HANDOVER", "AII_SCOPEDECIDE"} {
		for _, form := range []string{"regular", "fifo"} {
			for _, name := range []string{"helper", "./helper", "test/../helper"} {
				t.Run(helper+"/"+form+"/"+name, func(t *testing.T) {
					for _, p := range []string{filepath.Join(root, "helper"), filepath.Join(onPath, "helper")} {
						os.Remove(p)
					}
					if es, _ := os.ReadDir(markers); len(es) != 0 {
						t.Fatalf("markers left by an earlier case: %v", es)
					}
					here := filepath.Join(root, "helper")
					if form == "fifo" {
						if err := syscall.Mkfifo(here, 0o755); err != nil {
							t.Fatal(err)
						}
					} else if err := os.WriteFile(here, []byte("#!/bin/sh\n: > "+shellQuote(filepath.Join(markers, "here"))+"\n"), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(onPath, "helper"), []byte("#!/bin/sh\n: > "+shellQuote(filepath.Join(markers, "path"))+"\n# other contents\n"), 0o755); err != nil {
						t.Fatal(err)
					}
					evidence, tmpParent := t.TempDir(), t.TempDir()
					ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
					defer cancel()
					var env []string
					for _, kv := range os.Environ() {
						if strings.HasPrefix(kv, "AII_PRIVATE_TERMS=") || strings.HasPrefix(kv, "AII_GATE_") || strings.HasPrefix(kv, "GATE_ONLY=") ||
							strings.HasPrefix(kv, "EVIDENCE_DIR=") || strings.HasPrefix(kv, "AII_GATETMP=") || strings.HasPrefix(kv, "AII_HANDOVER=") || strings.HasPrefix(kv, "AII_SCOPEDECIDE=") || strings.HasPrefix(kv, "PATH=") {
							continue
						}
						env = append(env, kv)
					}
					cmd := gateCommand(t, ctx, root, tmpParent, append(env, helper+"="+name, "PATH="+onPath+":"+os.Getenv("PATH"), "AII_GO="+filepath.Join(state, "go"), "GATE_ONLY=wall",
						"AII_GATE_LOCK="+filepath.Join(state, "fixture.lock"), "EVIDENCE_DIR="+evidence))
					out, err := cmd.CombinedOutput()
					if ctx.Err() != nil {
						t.Fatalf("the gate given %s=%s did not end: it opened the name in its working folder:\n%s", helper, name, out)
					}
					var ee *exec.ExitError
					if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(string(out), "gate: "+helper+" names '"+name+"', not an absolute path") {
						t.Fatalf("the gate given %s=%s: %v, want exit 2 and the refusal:\n%s", helper, name, err, out)
					}
					if es, err := os.ReadDir(markers); err != nil || len(es) != 0 {
						t.Fatalf("the gate given %s=%s ran %v (%v):\n%s", helper, name, es, err, out)
					}
					if raw, err := os.ReadFile(filepath.Join(evidence, "gate.log")); err == nil && strings.Contains(string(raw), "tool ") {
						t.Fatalf("the gate given %s=%s wrote a tool line:\n%s", helper, name, raw)
					}
					if es, err := os.ReadDir(tmpParent); err != nil || len(es) != 0 {
						t.Fatalf("the gate given %s=%s made %v below its temporary parent (%v)", helper, name, es, err)
					}
				})
			}
		}
	}

	fifo, plain := filepath.Join(base, "helper-fifo"), filepath.Join(base, "helper-plain")
	if err := syscall.Mkfifo(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n: > "+shellQuote(filepath.Join(markers, "plain"))+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, helper := range []string{"AII_GATETMP", "AII_HANDOVER", "AII_SCOPEDECIDE"} {
		for _, p := range []string{fifo, plain, base} {
			t.Run(helper+"/absolute/"+filepath.Base(p), func(t *testing.T) {
				evidence, tmpParent := t.TempDir(), t.TempDir()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				var env []string
				for _, kv := range os.Environ() {
					if strings.HasPrefix(kv, "AII_PRIVATE_TERMS=") || strings.HasPrefix(kv, "AII_GATE_") || strings.HasPrefix(kv, "GATE_ONLY=") ||
						strings.HasPrefix(kv, "EVIDENCE_DIR=") || strings.HasPrefix(kv, "AII_GATETMP=") || strings.HasPrefix(kv, "AII_HANDOVER=") || strings.HasPrefix(kv, "AII_SCOPEDECIDE=") {
						continue
					}
					env = append(env, kv)
				}
				cmd := gateCommand(t, ctx, root, tmpParent, append(env, helper+"="+p, "AII_GO="+filepath.Join(state, "go"), "GATE_ONLY=wall",
					"AII_GATE_LOCK="+filepath.Join(state, "fixture.lock"), "EVIDENCE_DIR="+evidence))
				out, err := cmd.CombinedOutput()
				if ctx.Err() != nil {
					t.Fatalf("the gate given %s=%s did not end: it opened it:\n%s", helper, p, out)
				}
				var ee *exec.ExitError
				if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(string(out), "gate: "+helper+" names '"+p+"', which is not an executable regular file") {
					t.Fatalf("the gate given %s=%s: %v, want exit 2 and the refusal:\n%s", helper, p, err, out)
				}
				if es, err := os.ReadDir(markers); err != nil || len(es) != 0 {
					t.Fatalf("the gate given %s=%s ran %v (%v)", helper, p, es, err)
				}
				if es, err := os.ReadDir(tmpParent); err != nil || len(es) != 0 {
					t.Fatalf("the gate given %s=%s made %v below its temporary parent (%v)", helper, p, es, err)
				}
			})
		}
	}
}
