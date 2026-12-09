//go:build windows

package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/consolewin"
	"github.com/aiii-dot-id/aii-os/internal/hostcap"
	"github.com/aiii-dot-id/aii-os/internal/install"
)

//go:embed payload
var payload embed.FS

const appDirName = `Programs\AII OS`

func main() {
	if err := runInstall(); err != nil {
		alert("Setup could not finish.\n\n" + err.Error())
		os.Exit(1)
	}
}

func runInstall() error {

	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return fmt.Errorf("this installer cannot run here: %s", cap.Reason)
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return fmt.Errorf("LOCALAPPDATA is not set, so there is nowhere per-user to install")
	}
	dest := filepath.Join(local, appDirName)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dest, err)
	}

	return runInstallWith(dest, payload, installHooks{
		stop:     stopOurProcesses,
		rename:   os.Rename,
		shortcut: shortcut,
		launch:   launchInstalled,
	})
}

func launchInstalled(launcher, dest string) error {

	p, err := install.StartDetached(func() *exec.Cmd {
		c := exec.Command(launcher)
		c.Dir = dest
		return c
	})
	if err != nil {
		return err
	}
	_ = p.Release()
	return nil
}

func startMenuDir() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`)
}

func shortcut(dir, name, target, workdir string) error {
	if dir == "" {
		return fmt.Errorf("no Start Menu directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	lnk := filepath.Join(dir, name+".lnk")

	ps := strings.Join([]string{
		"$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:AII_SHORTCUT);",
		"$s.TargetPath = $env:AII_SHORTCUT_TARGET;",
		"$s.WorkingDirectory = $env:AII_SHORTCUT_DIR;",
		"$s.Description = 'AII OS';",
		"$s.Save()",
	}, " ")
	c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	c.Env = append(os.Environ(), "AII_SHORTCUT="+lnk, "AII_SHORTCUT_TARGET="+target, "AII_SHORTCUT_DIR="+workdir)
	consolewin.Hide(c)
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func alert(msg string) {
	fmt.Fprintln(os.Stderr, msg)

	c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"Add-Type -AssemblyName PresentationFramework; [void][System.Windows.MessageBox]::Show($env:AII_BOX_TEXT, 'AII OS Setup')")
	msg = strings.ReplaceAll(msg, "\x00", "")
	if len(msg) > 8<<10 {
		msg = strings.ToValidUTF8(msg[:8<<10-len("…")], "") + "…"
	}
	c.Env = append(os.Environ(), "AII_BOX_TEXT="+msg)
	consolewin.Hide(c)
	_ = c.Run()
}

func installedDocument(name string) bool {
	return name == "LICENSE" || name == "THIRD_PARTY_LICENSES"
}

type payloadFile struct {
	name string
	data []byte
	mode os.FileMode
}

type stagedFile struct {
	target string
	staged string
	backup string
}

type movedFile struct {
	target      string
	backup      string
	hadOriginal bool
	placedNew   bool
}

type installHooks struct {
	stop            func(dest string) error
	rename          func(oldpath, newpath string) error
	shortcut        func(dir, name, target, workdir string) error
	launch          func(launcher, dest string) error
	onLockContended func()
}

func runInstallWith(dest string, payloadFS fs.FS, hooks installHooks) error {
	unlock, err := acquireDestLock(dest, destLockTimeout, hooks.onLockContended)
	if err != nil {
		return err
	}
	defer unlock()
	if err := hooks.stop(dest); err != nil {
		return fmt.Errorf("stop running AII OS processes in %s: %w", dest, err)
	}
	if err := installPayloadWith(dest, payloadFS, hooks.rename); err != nil {
		return err
	}
	launcher := filepath.Join(dest, "AII OS.exe")
	if hooks.shortcut != nil {
		if err := hooks.shortcut(startMenuDir(), "AII OS", launcher, dest); err != nil {

			alert("AII OS is installed, but the Start Menu shortcut could not be created:\n\n" + err.Error())
		}
	}
	if hooks.launch != nil {
		if err := hooks.launch(launcher, dest); err != nil {
			return fmt.Errorf("start AII OS: %w", err)
		}
	}
	return nil
}

func installPayload(dest string, payloadFS fs.FS) error {
	return installPayloadWith(dest, payloadFS, os.Rename)
}

func installPayloadWith(dest string, payloadFS fs.FS, rename func(oldpath, newpath string) error) error {
	entries, err := fs.ReadDir(payloadFS, "payload")
	if err != nil {
		return fmt.Errorf("read payload: %w", err)
	}
	var files []payloadFile
	installed := 0
	for _, e := range entries {

		isExe := strings.HasSuffix(strings.ToLower(e.Name()), ".exe")
		if e.IsDir() || (!isExe && !installedDocument(e.Name())) {
			continue
		}
		b, err := fs.ReadFile(payloadFS, "payload/"+e.Name())
		if err != nil {
			return fmt.Errorf("read %s: %w", e.Name(), err)
		}
		mode := os.FileMode(0o644)
		if isExe {
			mode = 0o755
			installed++
		}
		files = append(files, payloadFile{name: e.Name(), data: b, mode: mode})
	}
	if installed == 0 {
		return fmt.Errorf("this installer carries no program — it was built without its payload")
	}

	var nonceBytes [8]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return fmt.Errorf("generate staging nonce: %w", err)
	}
	nonce := hex.EncodeToString(nonceBytes[:])

	staged := make([]stagedFile, 0, len(files))
	cleanupStaged := func() {
		for _, s := range staged {
			if s.staged != "" {
				_ = os.Remove(s.staged)
			}
		}
	}

	for _, f := range files {
		target := filepath.Join(dest, f.name)
		if fi, err := os.Lstat(target); err == nil {
			if !fi.Mode().IsRegular() {
				cleanupStaged()
				return fmt.Errorf("write %s: destination is not a regular file (%s)", target, fi.Mode())
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			cleanupStaged()
			return fmt.Errorf("write %s: %w", target, err)
		}
	}
	for _, f := range files {
		target := filepath.Join(dest, f.name)
		stagePath := filepath.Join(dest, ".aii-setup-new-"+nonce+"-"+f.name)
		backupPath := filepath.Join(dest, ".aii-setup-old-"+nonce+"-"+f.name)
		if err := writeExclusiveFile(stagePath, f.data, f.mode); err != nil {
			cleanupStaged()
			return fmt.Errorf("write %s: %w", target, err)
		}
		staged = append(staged, stagedFile{target: target, staged: stagePath, backup: backupPath})
	}

	var moved []movedFile
	rollback := func(cause error) error {
		cleanupStaged()
		var rbErrs []error
		for i := len(moved) - 1; i >= 0; i-- {
			m := moved[i]
			if m.hadOriginal {
				if rerr := rename(m.backup, m.target); rerr != nil {
					rbErrs = append(rbErrs, fmt.Errorf("partial installation remains: rollback restore %s: %w", m.target, rerr))
				}
			} else if m.placedNew {
				if rerr := os.Remove(m.target); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
					rbErrs = append(rbErrs, fmt.Errorf("partial installation remains: rollback remove %s: %w", m.target, rerr))
				}
			}
		}
		if len(rbErrs) > 0 {
			return errors.Join(append([]error{cause}, rbErrs...)...)
		}
		return cause
	}

	for i := range staged {
		s := &staged[i]
		fi, statErr := os.Lstat(s.target)
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return rollback(fmt.Errorf("write %s: %w", s.target, statErr))
		}
		hadOriginal := statErr == nil
		if hadOriginal && !fi.Mode().IsRegular() {
			return rollback(fmt.Errorf("write %s: destination is not a regular file (%s)", s.target, fi.Mode()))
		}
		if hadOriginal {
			if err := rename(s.target, s.backup); err != nil {
				return rollback(fmt.Errorf("write %s: %w", s.target, err))
			}
			moved = append(moved, movedFile{target: s.target, backup: s.backup, hadOriginal: true})
		}
		if err := rename(s.staged, s.target); err != nil {
			return rollback(fmt.Errorf("write %s: %w", s.target, err))
		}
		s.staged = ""
		if hadOriginal {
			moved[len(moved)-1].placedNew = true
		} else {
			moved = append(moved, movedFile{target: s.target, placedNew: true})
		}
	}

	for _, m := range moved {
		if m.hadOriginal {
			_ = os.Remove(m.backup)
		}
	}
	return nil
}

func writeExclusiveFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}
