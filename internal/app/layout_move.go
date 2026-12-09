package app

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

const (
	layoutMoved = "Moved config.json and providers.json into the config folder so the identity's shell can run."

	layoutMovedConfigOnly = "Moved config.json into the config folder so the identity's shell can run."

	layoutStaysWindows = "The identity's shell cannot run while config.json and providers.json sit directly in the identity's folder %s; move both into %s, with the identity stopped."

	layoutStaysConfigOnly = "The identity's shell cannot run while config.json sits directly in the identity's folder %s; move it into %s, with the identity stopped."

	layoutResidue = "Moved config.json into %s. These files are still directly in the identity's folder %s and are no longer read: %s. Remove them with the identity stopped once you have checked them against the copies in %s."

	layoutResidueOne = "Moved config.json into %s. This file is still directly in the identity's folder %s and is no longer read: %s. Remove it with the identity stopped once you have checked it against the copy in %s."

	layoutConflict = "The identity's shell is unavailable. Two different %s files were found, one directly in the identity's folder %s and one in %s. Both were kept. With the identity stopped, keep a copy of each elsewhere, put the settings you want into both files so that their contents are identical, byte for byte, then start the identity again to finish the move."

	layoutPublishedUnconfirmed = "Moved config.json into %s, but the move could not be confirmed as finished, so files directly in the identity's folder %s may remain; a later start checks the move and retries the cleanup."

	layoutKept = "These files are still in %s and are no longer read: %s. No separate copy of them in %s could be checked against them, so they were kept. Do not remove them until you have saved a copy elsewhere."

	layoutShared = "The identity's shell is unavailable. %s is a second name for another file, so the move was not made and nothing was changed. With the identity stopped, make a copy of %s, remove the original, give the copy its name, then start the identity again."
)

type errSharedFile struct{ path, other string }

func (e errSharedFile) Error() string {
	if e.other != "" {
		return fmt.Sprintf("%s and %s are two names of one file", e.path, e.other)
	}
	return fmt.Sprintf("%s has another name", e.path)
}

type errConfigFolderConflict struct{ name, beside, there string }

func (e errConfigFolderConflict) Error() string {
	return fmt.Sprintf("%s exists and is not the same as %s in the identity's folder", e.there, e.beside)
}

const layoutMoveRecord = ".old-layout-move"

var layoutFoldCase = runtime.GOOS == "windows"

var layoutPublish = func(from, to string) (bool, error) {
	return atomicfile.PublishNew(from, to)
}

var layoutNamesOf = atomicfile.NamesOf

func layoutKey(name string) string {
	if layoutFoldCase {
		return strings.ToLower(name)
	}
	return name
}

var layoutMoveAtStart = runtime.GOOS == "windows" || runtime.GOOS == "linux"

var layoutMoveStep = func(step string) {}

func (c *Config) MarkChosenByLayout() { c.chosenByLayout = true }

func (a *App) moveOldLayoutAtStart() (say func()) {
	cfg := a.configSnapshot()
	if !layoutMoveAtStart || !cfg.chosenByLayout || cfg.SourcePath == "" {
		return func() {}
	}
	inForce, say := moveOldLayout(cfg.SourcePath)
	if inForce != cfg.SourcePath {
		a.cfgMu.Lock()
		a.cfg.SourcePath = inForce
		a.cfgMu.Unlock()
	}
	return say
}

func moveOldLayout(configPath string) (inForce string, say func()) {
	nothing := func() {}
	abs, err := filepath.Abs(configPath)
	if err != nil || filepath.Base(abs) != ConfigFileName {
		return configPath, nothing
	}
	dir := filepath.Dir(abs)
	if filepath.Base(dir) == ConfigDirName {
		home := filepath.Dir(dir)
		removed, left, kept, ferr := finishOldLayout(home)
		if len(removed) == 0 && len(left) == 0 && len(kept) == 0 && ferr == nil {
			return configPath, nothing
		}

		return configPath, func() { sayMoved(home, left, kept, ferr) }
	}
	home := dir
	if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
		return configPath, nothing
	}
	unsynced, err := moveIntoConfigFolder(home)
	var conflict errConfigFolderConflict
	if errors.As(err, &conflict) {
		return configPath, func() {
			logsink.Warn("config.refusal", layoutConflict+" (%s; %s)", conflict.name, home, filepath.Join(home, ConfigDirName), conflict.beside, conflict.there)
		}
	}
	var shared errSharedFile
	if errors.As(err, &shared) {
		return configPath, func() { logsink.Warn("config.refusal", layoutShared+" (%v)", shared.path, shared.path, shared) }
	}
	if err != nil {
		return configPath, func() { logsink.Warn("config.refusal", "%s (%v)", staysLine(home), err) }
	}
	inForce = filepath.Join(filepath.Dir(configPath), ConfigDirName, ConfigFileName)
	if unsynced != nil {

		return inForce, func() { sayMoved(home, nil, nil, unsynced) }
	}
	_, left, kept, ferr := finishOldLayout(home)
	return inForce, func() { sayMoved(home, left, kept, ferr) }
}

func sayMoved(home string, left, kept []string, errs ...error) {
	folder := filepath.Join(home, ConfigDirName)
	err := errors.Join(errs...)
	switch {
	case err != nil:
		logsink.Warn("config.refusal", layoutPublishedUnconfirmed, folder, home)
	case len(left) == 0 && len(kept) == 0:
		logsink.Info("config.decision", "%s", movedLine(home))
	}
	switch {
	case len(left) == 1:
		logsink.Warn("config.refusal", layoutResidueOne, folder, home, left[0], folder)
	case len(left) > 1:
		logsink.Warn("config.refusal", layoutResidue, folder, home, strings.Join(left, ", "), folder)
	}
	if len(kept) > 0 {
		logsink.Warn("config.refusal", layoutKept, home, strings.Join(kept, ", "), folder)
	}
	if err != nil {
		logsink.Warn("config.error", "%v", err)
	}
}

func movedLine(home string) string {
	if _, err := os.Lstat(filepath.Join(home, ConfigDirName, ProvidersFileName)); err == nil {
		return layoutMoved
	}
	return layoutMovedConfigOnly
}

func staysLine(home string) string {
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	said := layoutStaysWindows
	if _, err := os.Lstat(filepath.Join(home, ProvidersFileName)); errors.Is(err, os.ErrNotExist) {
		said = layoutStaysConfigOnly
	}
	return fmt.Sprintf(said, home, filepath.Join(home, ConfigDirName))
}

func moveIntoConfigFolder(home string) (unsynced, err error) {
	beside := filepath.Join(home, ConfigFileName)
	folder := filepath.Join(home, ConfigDirName)
	target := filepath.Join(folder, ConfigFileName)

	if fi, err := os.Lstat(beside); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", beside)
	}

	if install.UnderAFile(target) {
		return nil, fmt.Errorf("%s is a file, not a folder", folder)
	}
	if _, err := os.Lstat(target); err == nil {
		return nil, fmt.Errorf("%s already exists", target)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	made := false
	if fi, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		made = true
	} else if err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", folder)
	} else if ok, err := fileperm.IsOwnerOnlyDir(folder); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("%w: %s", fileperm.ErrNotOwnerOnly, folder)
	}

	names, other, err := oldLayoutFiles(home)
	if err != nil {
		return nil, err
	}
	if len(other) > 0 {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Join(home, other[0]))
	}
	for i, n := range names {
		for _, m := range names[:i] {
			if layoutKey(m) == layoutKey(n) {
				return nil, fmt.Errorf("%s and %s are both in the identity's folder", filepath.Join(home, m), filepath.Join(home, n))
			}
		}
	}

	if !made {
		there, thereOther, err := oldLayoutFiles(folder)
		if err != nil {
			return nil, err
		}
		if len(thereOther) > 0 {
			return nil, fmt.Errorf("%s exists and is not a regular file", filepath.Join(folder, thereOther[0]))
		}
		for _, t := range there {
			i := slices.IndexFunc(names, func(n string) bool { return layoutKey(n) == layoutKey(t) })
			if i < 0 {
				return nil, fmt.Errorf("%s exists with no %s in the identity's folder to replace it", filepath.Join(folder, t), t)
			}
			if !sameRegularFile(filepath.Join(home, names[i]), filepath.Join(folder, t)) {
				return nil, errConfigFolderConflict{name: names[i], beside: filepath.Join(home, names[i]), there: filepath.Join(folder, t)}
			}
		}
	}

	record := filepath.Join(folder, layoutMoveRecord)
	if !made {
		if _, err := readMoveRecord(record); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}

	touched := make([]string, 0, 2*len(names)+2)
	touched = append(touched, beside)
	for _, n := range names {
		touched = append(touched, filepath.Join(home, n))
	}
	if !made {
		there, _, err := oldLayoutFiles(folder)
		if err != nil {
			return nil, err
		}
		for _, t := range there {
			touched = append(touched, filepath.Join(folder, t))
		}
		touched = append(touched, record)
	}
	if err := oneNameEach(touched); err != nil {
		return nil, err
	}

	if made {
		if err := fileperm.MkdirOwnerOnly(folder); err != nil {
			return nil, err
		}
	}

	takeBack := func(cause error) error {
		if rerr := os.Remove(filepath.Join(folder, layoutMoveRecord)); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			cause = errors.Join(cause, rerr)
		}
		for _, n := range names {
			if rerr := atomicfile.Remove(filepath.Join(folder, n)); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				cause = errors.Join(cause, rerr)
			}
		}
		if made {
			if rerr := os.Remove(folder); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				cause = errors.Join(cause, rerr)
			}
		}
		return cause
	}
	if err := atomicfile.SyncDir(home); err != nil {
		return nil, takeBack(err)
	}
	layoutMoveStep("folder")

	if published, err := atomicfile.WriteReplace(filepath.Join(folder, layoutMoveRecord), []byte(strings.Join(names, "\n")+"\n"), 0o600); err != nil {
		if published {
			err = fmt.Errorf("%s published but not durable: %w", filepath.Join(folder, layoutMoveRecord), err)
		}
		return nil, takeBack(err)
	}
	layoutMoveStep("recorded")
	for _, n := range names {
		data, err := atomicfile.ReadFile(filepath.Join(home, n))
		if err != nil {
			return nil, takeBack(err)
		}

		if published, err := atomicfile.WriteReplace(filepath.Join(folder, n), data, 0o600); err != nil {
			if published {
				err = fmt.Errorf("%s published but not durable: %w", filepath.Join(folder, n), err)
			}
			return nil, takeBack(err)
		}
		layoutMoveStep("copied " + n)
	}
	if err := atomicfile.SyncDir(folder); err != nil {
		return nil, takeBack(err)
	}

	published, perr := layoutPublish(beside, target)
	if !published {
		return nil, takeBack(perr)
	}
	unsynced = errors.Join(perr, atomicfile.SyncDir(folder), atomicfile.SyncDir(home))
	layoutMoveStep("committed")
	return unsynced, nil
}

func finishOldLayout(home string) (removed, left, kept []string, err error) {
	folder := filepath.Join(home, ConfigDirName)
	record := filepath.Join(folder, layoutMoveRecord)

	recorded, rerr := readMoveRecord(record)
	if errors.Is(rerr, fs.ErrNotExist) {
		return nil, nil, nil, nil
	}
	if rerr != nil {
		return nil, nil, nil, rerr
	}

	for _, n := range recorded {
		besidePath, copyPath := filepath.Join(home, n), filepath.Join(folder, n)
		b, berr := os.Lstat(besidePath)
		if errors.Is(berr, fs.ErrNotExist) {
			continue
		}
		if berr != nil {
			err = errors.Join(err, berr)
			continue
		}
		c, cerr := os.Lstat(copyPath)
		if cerr != nil && !errors.Is(cerr, fs.ErrNotExist) {
			err = errors.Join(err, cerr)
			continue
		}
		if cerr != nil || !b.Mode().IsRegular() || !c.Mode().IsRegular() || os.SameFile(b, c) {
			kept = append(kept, n)
			continue
		}

		count, nerr := layoutNamesOf(besidePath)
		if nerr != nil {
			err = errors.Join(err, fmt.Errorf("%s could not be asked whether it has another name: %w", besidePath, nerr))
			continue
		}
		if count != 1 {
			kept = append(kept, n)
			continue
		}
		same, serr := sameBytes(besidePath, copyPath)
		if serr != nil {
			err = errors.Join(err, serr)
			continue
		}
		if !same {
			left = append(left, n)
			continue
		}
		if xerr := atomicfile.Remove(besidePath); xerr != nil {
			left = append(left, n)
			err = errors.Join(err, xerr)
			continue
		}
		removed = append(removed, n)
		layoutMoveStep("removed " + n)
	}
	if len(removed) > 0 {
		err = errors.Join(err, atomicfile.SyncDir(home))
	}
	if len(left) == 0 && err == nil {
		if xerr := os.Remove(record); xerr != nil && !errors.Is(xerr, fs.ErrNotExist) {
			err = xerr
		} else {
			err = atomicfile.SyncDir(folder)
		}
	}
	return removed, left, kept, err
}

func readMoveRecord(record string) ([]string, error) {
	ri, err := os.Lstat(record)
	if err != nil {
		return nil, err
	}
	if !ri.Mode().IsRegular() {
		return nil, fmt.Errorf("%s exists and is not a regular file", record)
	}
	if count, err := layoutNamesOf(record); err != nil {
		return nil, fmt.Errorf("%s could not be asked whether it has another name: %w", record, err)
	} else if count != 1 {
		return nil, errSharedFile{path: record}
	}
	raw, err := atomicfile.ReadFile(record)
	if err != nil {
		return nil, err
	}
	if after, err := os.Lstat(record); err != nil || !os.SameFile(ri, after) {
		return nil, fmt.Errorf("%s changed while it was read", record)
	}
	var names []string
	seen := map[string]bool{}
	for _, n := range strings.Split(string(raw), "\n") {
		if n == "" {
			continue
		}
		if named, _ := oldLayoutName(n); !named || filepath.Base(n) != n {
			return nil, fmt.Errorf("%s names %q, which no move copies", record, n)
		}
		if seen[layoutKey(n)] {
			return nil, fmt.Errorf("%s names %q twice", record, n)
		}
		seen[layoutKey(n)] = true
		names = append(names, n)
	}
	return names, nil
}

func sameBytes(a, b string) (bool, error) {
	x, err := atomicfile.ReadFile(a)
	if err != nil {
		return false, err
	}
	y, err := atomicfile.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(x, y), nil
}

func oneNameEach(paths []string) error {
	for i, p := range paths {
		pi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !pi.Mode().IsRegular() {
			continue
		}
		n, err := layoutNamesOf(p)
		if err != nil {
			return fmt.Errorf("%s could not be asked whether it has another name: %w", p, err)
		}
		if n == 1 {
			continue
		}
		e := errSharedFile{path: p}
		for j, q := range paths {
			if qi, err := os.Lstat(q); j != i && err == nil && os.SameFile(pi, qi) {
				e.other = q
				break
			}
		}
		return e
	}
	return nil
}

func sameRegularFile(a, b string) bool {
	for _, p := range []string{a, b} {
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	x, err := atomicfile.ReadFile(a)
	if err != nil {
		return false
	}
	y, err := atomicfile.ReadFile(b)
	return err == nil && bytes.Equal(x, y)
}

func oldLayoutFiles(dir string) (files, other []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		n := e.Name()
		named, keptUnder := oldLayoutName(n)
		switch {
		case !named, keptUnder && e.IsDir():
		case e.Type().IsRegular():
			files = append(files, n)
		default:
			other = append(other, n)
		}
	}
	sort.Strings(files)
	sort.Strings(other)
	return files, other, nil
}

func oldLayoutName(name string) (named, keptUnder bool) {
	key := layoutKey(name)
	if key == layoutKey(ProvidersFileName) {
		return true, false
	}
	for _, file := range []string{ConfigFileName, ProvidersFileName} {
		rest, ok := strings.CutPrefix(key, layoutKey(file))
		if !ok || rest == "" {
			continue
		}
		switch rest {
		case layoutKey(configBeforeUpdate), layoutKey(configRolledBack), layoutKey(configRefusedOnce):
			return true, false
		}
		if v, ok := strings.CutPrefix(rest, layoutKey(configKeptUnder)); ok && version.Valid(v) {
			return true, true
		}
	}
	return false, false
}
