package continuity

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const privateWorkPrefix = ".aii-snapshot-clear-"

var privateWorkName = regexp.MustCompile(`^\.aii-snapshot-clear-[0-9]+\.tmp$`)

const redirectedDataDirSentence = noPrivateSnapshotWorkspace + redirectedDataDirReason

const noPrivateSnapshotWorkspace = "no private snapshot workspace: "

const redirectedDataDirReason = "the identity's data folder %s is redirected: it leads to %s. Backups are written only into a data folder that is a real folder at its own name. To fix it, with the identity stopped, make %s itself a real folder instead of a link or junction, then start the identity again."

var ErrDataDirRedirected = errors.New("the data folder is not named by its own path")

type redirectedDataDir struct{ name, leads string }

func (e *redirectedDataDir) Error() string { return noPrivateSnapshotWorkspace + e.reason() }

func (e *redirectedDataDir) reason() string {
	return fmt.Sprintf(redirectedDataDirReason, e.name, e.leads, e.name)
}

func (e *redirectedDataDir) Is(target error) bool { return target == ErrDataDirRedirected }

const driveNamedDataDirSentence = noPrivateSnapshotWorkspace + driveNamedDataDirReason

const driveNamedDataDirReason = "the identity's data folder %s is named through a drive letter that stands for %s. Backups are written only into a data folder named by its own path, so none is written while the identity is started under that drive letter."

var ErrDataDirNamedThroughDrive = errors.New("the data folder is named through a drive letter that stands for another path")

type driveNamedDataDir struct{ name, own string }

func (e *driveNamedDataDir) Error() string { return noPrivateSnapshotWorkspace + e.reason() }

func (e *driveNamedDataDir) reason() string {
	return fmt.Sprintf(driveNamedDataDirReason, e.name, e.own)
}

func (e *driveNamedDataDir) Is(target error) bool {
	return target == ErrDataDirNamedThroughDrive || target == ErrDataDirRedirected
}

const deviceNamedDataDirReason = "the identity's data folder %s uses an extended or device path form that backups do not accept. Backups are written only into a data folder named by its own path."

type deviceNamedDataDir struct{ name string }

func (e *deviceNamedDataDir) Error() string { return noPrivateSnapshotWorkspace + e.reason() }

func (e *deviceNamedDataDir) reason() string {
	return fmt.Sprintf(deviceNamedDataDirReason, e.name)
}

func (e *deviceNamedDataDir) Is(target error) bool { return target == ErrDataDirRedirected }

func isPathSep(b byte) bool { return b == '\\' || b == '/' }

func isDriveRootPath(s string) bool {
	if len(s) < 3 || s[1] != ':' || !isPathSep(s[2]) {
		return false
	}
	l := s[0] | 0x20
	return l >= 'a' && l <= 'z'
}

func unwrapDrivePrefix(name string) (unwrapped string, refused bool) {
	if len(name) >= 3 && name[0] == '\\' && name[1] == '?' && name[2] == '?' &&
		(len(name) == 3 || isPathSep(name[3])) {
		return "", true
	}
	if len(name) >= 3 && isPathSep(name[0]) && isPathSep(name[1]) && (name[2] == '?' || name[2] == '.') &&
		(len(name) == 3 || isPathSep(name[3])) {
		if len(name) >= 4 && isPathSep(name[3]) && isDriveRootPath(name[4:]) {
			return name[4:], false
		}
		return "", true
	}
	return name, false
}

func dataDirOwnPath(dataDir string) (string, error) {
	if dataDir == "" {
		return "", errors.New("no private snapshot workspace: the private data directory is unknown")
	}

	if runtime.GOOS == "windows" {
		if _, deviceRefused := unwrapDrivePrefix(dataDir); deviceRefused {
			return "", &deviceNamedDataDir{name: dataDir}
		}
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return "", fmt.Errorf("no private snapshot workspace: %w", err)
	}
	return Settings{PrivateDataDir: root}.ownPathWith(firewall.ResolveExisting)
}

func (cfg Settings) ownPathWith(resolve func(string) (string, error)) (string, error) {
	root := cfg.PrivateDataDir
	unwrapped, deviceRefused := unwrapDrivePrefix(root)
	if deviceRefused {
		return "", &deviceNamedDataDir{name: root}
	}
	resolved, err := resolve(root)
	if err != nil {
		return "", fmt.Errorf("no private snapshot workspace: %w", err)
	}
	if root == resolved {
		return root, nil
	}
	if differsOnlyByDriveName(unwrapped, resolved, resolve) {
		return "", &driveNamedDataDir{name: root, own: resolved}
	}
	if unwrapped == resolved {
		return root, nil
	}
	if onlyAFolderAboveLeadsElsewhere(root, unwrapped, resolved, resolve) {
		return root, nil
	}
	return "", &redirectedDataDir{name: root, leads: resolved}
}

func onlyAFolderAboveLeadsElsewhere(name, unwrapped, own string, resolve func(string) (string, error)) bool {
	if len(unwrapped) >= 2 && unwrapped[1] == ':' {
		if !isDriveRootPath(unwrapped) {
			return false
		}
		if at, err := resolve(unwrapped[:3]); err != nil || !strings.EqualFold(at, unwrapped[:3]) {
			return false
		}
	}
	above := filepath.Dir(name)
	if above == name {
		return false
	}
	at, err := resolve(above)
	return err == nil && filepath.Join(at, filepath.Base(name)) == own
}

func differsOnlyByDriveName(name, own string, resolve func(string) (string, error)) bool {
	if !isDriveRootPath(name) {
		return false
	}
	drive := name[:3]
	at, err := resolve(drive)
	if err != nil || strings.EqualFold(at, drive) {
		return false
	}
	if len(name) == 3 {
		return strings.TrimRight(at, `\/`) == strings.TrimRight(own, `\/`)
	}
	return strings.TrimRight(at, `\/`)+name[2:] == own
}

func RedirectedReason(err error) string {
	if r, ok := err.(interface{ reason() string }); ok {
		return r.reason()
	}
	return err.Error()
}

const redirectedSnapshotSentence = "the snapshot was not kept, and nothing was published, because %s What you had before stands."

type snapshotRefusedAsRedirected struct{ refusal error }

func (e *snapshotRefusedAsRedirected) Error() string {
	return fmt.Sprintf(redirectedSnapshotSentence, RedirectedReason(e.refusal))
}

func (e *snapshotRefusedAsRedirected) Unwrap() error { return e.refusal }

func (r *Runtime) snapshotLayoutPaths(cfg Settings, backups string) (string, error) {
	root, err := dataDirOwnPath(cfg.PrivateDataDir)
	if err != nil {
		return "", err
	}
	active := r.w.Active(cfg.Identity)
	for _, path := range []string{active.LedgerPath, active.DBPath} {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		if filepath.Dir(abs) != root {
			return "", errors.New("the live ledger and database must share the installation’s private data directory for a snapshot")
		}
		info, err := os.Lstat(abs)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", errors.New("a live snapshot source is redirected or is not a regular file")
		}
	}
	dest, err := filepath.Abs(backups)
	if err != nil {
		return "", err
	}
	if dest != filepath.Join(root, BackupsDirName) {
		return "", errors.New("the backup directory is outside the private layout")
	}
	if err := backupsDirShape(root, dest); err != nil {
		return "", err
	}
	return root, nil
}

var (
	errBackupsNotADirectory = errors.New("the backup directory is redirected or is not a directory")
	errBackupsAliasesData   = errors.New("the backup directory aliases the live data directory")
)

func backupsDirShape(root, dest string) error {
	st, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errBackupsNotADirectory
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return err
	}
	if os.SameFile(rootInfo, st) {
		return errBackupsAliasesData
	}
	return nil
}

func (r *Runtime) snapshotLayout(cfg Settings, backups string) (string, error) {
	return r.snapshotLayoutWith(cfg, backups, snapshotRootAccess)
}

func (r *Runtime) snapshotLayoutWith(cfg Settings, backups string, checkAccess func(string) (bool, error)) (string, error) {
	root, err := r.snapshotLayoutPaths(cfg, backups)
	if err != nil {
		return "", err
	}
	private, err := checkAccess(root)
	if err != nil {
		return "", fmt.Errorf("no private snapshot workspace: %w", err)
	}
	if !private {
		return "", errors.New("no private snapshot workspace: the data directory is accessible to other accounts")
	}
	if err := destinationIsPrivate(filepath.Join(root, BackupsDirName)); err != nil {
		return "", err
	}
	return root, nil
}

func destinationIsPrivate(backups string) error {
	if _, err := os.Lstat(backups); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("no snapshot was made: %w", err)
	}
	ok, err := snapshotDestinationAccess(backups)
	if err != nil {
		return fmt.Errorf("no snapshot was made: %w", err)
	}
	if !ok {
		return errors.New("no snapshot was made: the backups folder lets other accounts in through permissions of its own")
	}
	return nil
}

func DataDirAcceptedForBackups(dataDir string) (ok bool, why string, err error) {

	if _, lerr := dataDirOwnPath(dataDir); lerr != nil {
		return false, "", lerr
	}
	private, err := snapshotRootAccess(dataDir)
	if err != nil {
		return false, "", err
	}
	if !private {
		return false, dataFolderNotPrivate, nil
	}
	backups := filepath.Join(dataDir, BackupsDirName)
	switch err := backupsDirShape(dataDir, backups); {
	case errors.Is(err, errBackupsNotADirectory):
		return false, "its backups folder is a link or a file, not a folder", nil
	case errors.Is(err, errBackupsAliasesData):
		return false, "its backups folder is the data folder itself", nil
	case err != nil:
		return false, "", err
	}
	if _, err := os.Lstat(backups); errors.Is(err, os.ErrNotExist) {
		return true, "", nil
	} else if err != nil {
		return false, "", err
	}
	closed, err := snapshotDestinationAccess(backups)
	if err != nil {
		return false, "", err
	}
	if !closed {
		return false, "its backups folder lets other accounts in through permissions of its own", nil
	}
	why, err = retainedBackupRefused(backups)
	if err != nil {
		return false, "", err
	}
	if why != "" {
		return false, why, nil
	}
	return true, "", nil
}

var retainedClosed = fileperm.RetainedClosedToOthers

func retainedBackupRefused(backups string) (string, error) {
	entries, err := os.ReadDir(backups)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		name := filepath.Join(BackupsDirName, e.Name())
		closed, err := retainedClosed(filepath.Join(backups, e.Name()))
		switch {
		case errors.Is(err, fileperm.ErrLinkOrJunction):
			return fmt.Sprintf("the retained backup %s is or holds a link or a junction, which is never followed", name), nil
		case errors.Is(err, fileperm.ErrSharedFile):

			return fmt.Sprintf("the retained backup %s holds a file that also has another file name, so its permissions were not changed", name), nil
		case err != nil:
			return "", fmt.Errorf("check the retained backup %s: %w", name, err)
		case !closed:
			return fmt.Sprintf("the retained backup %s lets other accounts in and could not be closed", name), nil
		}
	}
	return "", nil
}

func (r *Runtime) privateSnapshotWorkInRoot(root string, preflight func() error) (string, error) {
	if preflight != nil {
		if err := preflight(); err != nil {
			return "", err
		}
	}
	return makeWorkingSet(root, privateWorkPrefix+"*.tmp")
}

func (r *Runtime) privateSnapshotWorkForCapture(cfg Settings, root, backups string) (string, error) {
	return r.privateSnapshotWorkInRoot(root, func() error {
		return r.ensureCaptureSnapshotSpace(cfg, root, backups)
	})
}

func (r *Runtime) privateSnapshotWorkForProve(root, backups string, k keptSnapshot, summary *escrow.SnapshotSummary) (string, error) {
	return r.privateSnapshotWorkInRoot(root, func() error {
		return r.ensureProveSnapshotSpace(root, backups, k, summary)
	})
}

func (r *Runtime) privateSnapshotWorkForAdopt(root, backups string, k keptSnapshot, summary *escrow.SnapshotSummary) (string, error) {
	return r.privateSnapshotWorkInRoot(root, func() error {
		return r.ensureAdoptSnapshotSpace(root, backups, k, summary)
	})
}

func (r *Runtime) clearSnapshotWork(path string) error {
	err := os.RemoveAll(path)
	if err != nil {
		r.Alert("snapshot-debris", fmt.Sprintf("could not remove the private snapshot working copy at %s (%v); the next normal start will try again", path, err))
	}
	return err
}

func PrivateSnapshotEvidence(dataDir string) (string, error) {
	entries, err := os.ReadDir(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() && privateWorkName.MatchString(e.Name()) {
			return filepath.Join(dataDir, e.Name()), nil
		}
	}
	return "", nil
}

func (r *Runtime) sweepPrivateSnapshotWork(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		r.Alert("snapshot-debris", err.Error())
		return
	}
	for _, e := range entries {
		if e.IsDir() && privateWorkName.MatchString(e.Name()) {
			path := filepath.Join(root, e.Name())
			if err := os.RemoveAll(path); err != nil {
				r.Alert("snapshot-debris", fmt.Sprintf("could not remove interrupted snapshot work at %s: %v", path, err))
			} else {
				logsink.Warn("maintenance.end", "removed interrupted snapshot working copy from %s", path)
			}
		}
	}
}

func hasSnapshotDebris(privateDataDir, backupsDir string) (bool, error) {
	return hasSnapshotDebrisWith(privateDataDir, backupsDir, os.ReadDir)
}

func hasSnapshotDebrisWith(privateDataDir, backupsDir string, readDir func(string) ([]os.DirEntry, error)) (bool, error) {
	if privateDataDir != "" {
		st, err := os.Lstat(privateDataDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return false, err
			}
		} else if !st.IsDir() {
			return false, fmt.Errorf("private data directory is redirected or not a directory: %s", privateDataDir)
		} else {
			entries, rerr := readDir(privateDataDir)
			if rerr != nil {
				return false, rerr
			}
			for _, e := range entries {
				if e.IsDir() && privateWorkName.MatchString(e.Name()) {
					return true, nil
				}
			}
		}
	}
	if backupsDir != "" {
		st, err := os.Lstat(backupsDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return false, err
			}
		} else if !st.IsDir() {
			return false, fmt.Errorf("backup directory is redirected or not a directory: %s", backupsDir)
		} else {
			entries, rerr := readDir(backupsDir)
			if rerr != nil {
				return false, rerr
			}
			for _, e := range entries {
				isWorkDir := e.IsDir() && snapshotWorkDirName.MatchString(e.Name())
				isCipherFile := e.Type().IsRegular() && snapshotCipherWorkName.MatchString(e.Name())
				if isWorkDir || isCipherFile {
					return true, nil
				}
			}
		}
	}
	return false, nil
}
