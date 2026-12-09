//go:build linux

package test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheRunnerClearsTheGenesisFolderOfARunOfAnotherBootAsItStarts(t *testing.T) {
	sd := os.Getenv("AII_SCOPEDECIDE")
	if sd == "" {
		t.Fatal("no AII_SCOPEDECIDE: TestMain builds it")
	}
	source, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	const point = "\ncase \"$scope\" in\n\treference)"
	if strings.Count(string(source), point) != 1 {
		t.Fatal("could not locate the runner dispatch")
	}
	script := strings.Replace(string(source), point, "\ncase \"$scope\" in\n fixture-start)\n  exit 0 ;;\n reference)", 1)
	root := t.TempDir()
	for _, dir := range []string{"test", "tmp"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "test", "run_race_scope.sh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(root, "tmp")
	mounts := filepath.Join(root, "mountinfo")
	if err := os.WriteFile(mounts, []byte("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n22 1 0:26 / /proc rw - proc proc rw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	view := func(boot string) string {
		return fmt.Sprintf("AII_SCOPEDECIDE_SEAM=boot-id=%s,proc-magic=0x9fa0,mountinfo=%s,machine-id=0123456789abcdef0123456789abcdef,fs-type=0xef53,fs-dev=42", boot, mounts)
	}
	const then, now = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	left := func(boot string) string {
		cmd := exec.Command(sd, "mkrun", tmp)
		cmd.Env = append(os.Environ(), view(boot))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("mkrun: %v", err)
		}
		_, path, _ := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\t")
		if err := os.Mkdir(filepath.Join(path, "genesis"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "genesis", "genesis-live-v1.json"), []byte("synthetic: no token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ended, thisBoot := left(then), left(now)
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "test", "run_race_scope.sh"), "fixture-start")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "AII_GO="+goBin, "TMPDIR="+tmp, view(now))
	log, runErr := cmd.CombinedOutput()
	if ctx.Err() != nil || runErr != nil {
		t.Fatalf("the runner over the fixture: %v (%v); want it to pass:\n%s", runErr, ctx.Err(), log)
	}
	if _, err := os.Lstat(filepath.Join(ended, "genesis")); !os.IsNotExist(err) {
		t.Errorf("the genesis folder of a run of another boot is still there after the runner started (%v):\n%s", err, log)
	}
	if !strings.Contains(string(log), "test scope: genesis folders removed from earlier runs that ended: 1\n") {
		t.Errorf("the runner did not say it removed one genesis folder:\n%s", log)
	}
	if _, err := os.Lstat(filepath.Join(thisBoot, "genesis", "genesis-live-v1.json")); err != nil || !strings.Contains(string(log), "test scope: kept the genesis folder of "+thisBoot+": ") {
		t.Errorf("the run of this boot did not keep its genesis folder, named (%v):\n%s", err, log)
	}
}
