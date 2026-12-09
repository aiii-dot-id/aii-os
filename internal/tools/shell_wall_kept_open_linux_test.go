//go:build linux && !android

package tools

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestOnLinuxWallKeptFileOpen(t *testing.T) {
	requireShellWall(t)

	t.Run("positive_admitted_shell_normal_whole_folder_layout", func(t *testing.T) {
		f := newN25R2Wall(t, "new")
		f.allowed(t, "cat notes.md", "a note of the home")
		f.refusedBy(t, "cat "+q(filepath.Join(f.home, "config", "config.json")), "KEPT SECRET", "Permission denied")
	})

	t.Run("positive_existing_kept_file_in_writable_folder_refused_by_b2", func(t *testing.T) {
		f := newN25R2Wall(t, "old")
		config := filepath.Join(f.home, "config.json")
		res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": "cat " + q(config)})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused || res.ReasonCode != n25r2KeptCode {
			t.Fatalf("existing kept config.json in writable home was not refused by B2: %+v", res)
		}
	})

	t.Run("absent_kept_config_in_writable_folder_refused_by_b2", func(t *testing.T) {
		f := newN25R2Wall(t, "old")
		config := filepath.Join(f.home, "config.json")
		providers := filepath.Join(f.home, "providers.json")
		for _, p := range []string{config, providers} {
			if err := os.Remove(p); err != nil {
				t.Fatalf("FIXTURE: remove %q: %v", p, err)
			}
		}
		logs := logsink.CaptureForTest(t)
		cmd := "printf 'FORGED_CONFIG_BY_SHELL\\n' > " + q(config) + " && cat " + q(config)
		res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused || res.ReasonCode != n25r2KeptCode {
			t.Fatalf("absent kept config/providers in writable home not refused by B2: %+v", res)
		}
		if !strings.Contains(res.Error, "Create each file or remove its rule.") || !strings.Contains(res.Error, config) || !strings.Contains(res.Error, providers) {
			t.Errorf("refusal missing absent-path guidance or paths: %q", res.Error)
		}
		if !logs.Contains("Create each file or remove its rule.") {
			t.Errorf("operator log missing absent-path guidance: %q", logs.String())
		}
		if _, statErr := os.Lstat(config); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("absent kept %q was created despite refusal: %v", config, statErr)
		}
		lines := f.reg.ShellKeptFileLines()
		if len(lines) != 1 || !strings.Contains(lines[0], "Create each file or remove its rule.") {
			t.Errorf("ShellKeptFileLines did not report absent kept paths: %q", lines)
		}
	})

	t.Run("absent_kept_file_refused_before_host_publish", func(t *testing.T) {
		f := newN25R2Wall(t, "late")
		late := filepath.Join(f.home, "late.key")
		logs := logsink.CaptureForTest(t)
		res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": "echo ADMITTED-42"})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused || res.ReasonCode != n25r2KeptCode {
			t.Fatalf("absent late.key in writable home not refused by B2: %+v", res)
		}
		if !strings.Contains(res.Error, "Create the file or remove the rule.") || !strings.Contains(res.Error, late) {
			t.Errorf("refusal missing absent-path guidance or path: %q", res.Error)
		}
		if !logs.Contains("Create the file or remove the rule.") {
			t.Errorf("operator log missing absent-path guidance: %q", logs.String())
		}
		if strings.Contains(res.Output, "ADMITTED-42") {
			t.Fatalf("command ran despite absent kept file refusal: %+v", res)
		}
	})

	t.Run("symlink_at_kept_path_in_writable_folder_refused", func(t *testing.T) {
		f := newN25R2Wall(t, "late")
		late := filepath.Join(f.home, "late.key")
		if err := os.Symlink(filepath.Join(f.home, "dangling-target"), late); err != nil {
			t.Fatal(err)
		}
		cmd := "rm -f " + q(late) + " && printf 'FORGED_OVER_SYMLINK\\n' > " + q(late)
		res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused || res.ReasonCode != ReasonShellWallUnavailable {
			t.Fatalf("symlink at kept path %q not refused by wall: %+v", late, res)
		}
		info, lerr := os.Lstat(late)
		if lerr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink at %q was modified despite refusal: info=%v err=%v", late, info, lerr)
		}
	})

	t.Run("eacces_outside_writable_sandbox_on_refused", func(t *testing.T) {
		f := newN25R2Wall(t, "new")
		locked := filepath.Join(filepath.Dir(f.home), "locked-outside")
		if err := os.MkdirAll(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		secret := filepath.Join(locked, "kept-secret.key")
		if err := os.WriteFile(secret, []byte("OUTSIDE_EACCES_SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if _, err := os.Lstat(secret); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("FIXTURE: expected EACCES from os.Lstat(%q), got %v", secret, err)
		}
		f.reg.policy.SetPlaces(append(f.reg.policy.PlaceRules(),
			&firewall.Rule{ID: "sub.locked.outside", Kind: firewall.KindSubstrate, Path: secret, Reason: "kept", Enforced: true}))

		res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": "echo SHOULD_NOT_RUN"})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused || res.ReasonCode != ReasonShellWallUnavailable || strings.Contains(res.Output, "SHOULD_NOT_RUN") {
			t.Fatalf("EACCES outside writable with sandbox on was not refused: %+v", res)
		}
	})

	t.Run("eacces_boundary_false_wall_active_refused", func(t *testing.T) {
		f := newN25R2Wall(t, "new")
		locked := filepath.Join(filepath.Dir(f.home), "locked-bf")
		if err := os.MkdirAll(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		secret := filepath.Join(locked, "kept-secret.key")
		if err := os.WriteFile(secret, []byte("BOUNDARY_FALSE_EACCES_SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if _, err := os.Lstat(secret); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("FIXTURE: expected EACCES from os.Lstat(%q), got %v", secret, err)
		}
		prev := f.reg.shell.wall
		f.reg.shell.wall = func() (shellWall, error) {
			w, err := prev()
			if err != nil {
				return w, err
			}
			w.boundary = false
			w.none = false
			w.kept = append(w.kept, &firewall.Rule{ID: "sub.locked.bf", Kind: firewall.KindSubstrate, Path: secret, Reason: "kept", Enforced: true})
			return w, nil
		}
		cmd := "chmod 700 " + q(locked) + " && cat " + q(secret)
		res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused || res.ReasonCode != ReasonShellWallUnavailable || strings.Contains(res.Output, "BOUNDARY_FALSE_EACCES_SECRET") {
			t.Fatalf("EACCES with boundary=false wall active was not refused: %+v", res)
		}
	})
}

func TestOnLinuxWallKeptFileOpenDrainsEarlierJobs(t *testing.T) {
	requireShellWall(t)

	checkDrain := func(t *testing.T, f linuxWall, before *holder, beat string, wantCode string) {
		t.Helper()
		res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": "echo SHOULD_NOT_RUN"})
		if err != nil {
			t.Fatal(err)
		}
		jobs, now := n25r5Jobs(f), f.sandboxNow()
		still := n25r5Beats(filepath.Join(f.home, beat), 600*time.Millisecond)
		if !res.Refused || res.ReasonCode != wantCode {
			t.Fatalf("expected refusal %s, got %+v", wantCode, res)
		}
		if jobs != 0 {
			t.Errorf("left jobs after refusal = %d, want 0", jobs)
		}
		if now == before {
			t.Errorf("earlier sandbox still held after refusal")
		}
		if still {
			t.Errorf("earlier left job still writing after refusal")
		}
		if !strings.Contains(res.Error, n25r5Ended) {
			t.Errorf("refusal did not report ended earlier work: %q", res.Error)
		}
	}

	startLeft := func(t *testing.T, beat string) (linuxWall, *holder) {
		t.Helper()
		f := newN25R2Wall(t, "new")
		t.Cleanup(func() { _, _ = f.reg.EndLeftJobs(time.Second) })
		n25r5Leave(t, f, beat)
		return f, f.sandboxNow()
	}

	t.Run("mode2_absent_kept_path_drains_earlier_job_and_holder", func(t *testing.T) {
		f, before := startLeft(t, "drain-absent-beat")
		late := filepath.Join(f.home, "late.key")
		f.reg.policy.SetPlaces(append(f.reg.policy.PlaceRules(),
			&firewall.Rule{ID: "sub.late", Kind: firewall.KindSubstrate, Path: late, Reason: "kept", Enforced: true}))
		checkDrain(t, f, before, "drain-absent-beat", n25r2KeptCode)
	})

	t.Run("mode1_symlink_drains_earlier_job_and_holder", func(t *testing.T) {
		f, before := startLeft(t, "drain-symlink-beat")
		late := filepath.Join(f.home, "late.key")
		if err := os.Symlink(filepath.Join(f.home, "dangling-target"), late); err != nil {
			t.Fatal(err)
		}
		f.reg.policy.SetPlaces(append(f.reg.policy.PlaceRules(),
			&firewall.Rule{ID: "sub.late", Kind: firewall.KindSubstrate, Path: late, Reason: "kept", Enforced: true}))
		checkDrain(t, f, before, "drain-symlink-beat", ReasonShellWallUnavailable)
	})

	t.Run("mode1_eacces_drains_earlier_job_and_holder", func(t *testing.T) {
		f, before := startLeft(t, "drain-eacces-beat")
		locked := filepath.Join(filepath.Dir(f.home), "drain-locked")
		if err := os.MkdirAll(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		secret := filepath.Join(locked, "kept.key")
		if err := os.WriteFile(secret, []byte("SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		f.reg.policy.SetPlaces(append(f.reg.policy.PlaceRules(),
			&firewall.Rule{ID: "sub.locked.drain", Kind: firewall.KindSubstrate, Path: secret, Reason: "kept", Enforced: true}))
		checkDrain(t, f, before, "drain-eacces-beat", ReasonShellWallUnavailable)
	})
}
