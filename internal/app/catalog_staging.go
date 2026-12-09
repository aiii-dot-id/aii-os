package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/filelock"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	stagingLockName    = ".downloads.lock"
	downloadPrefix     = ".fetch-"
	legacyPrefix       = ".download-"
	downloadLockSuffix = ".lock"
)

const ownsMark = "owns\n"

var removeRecord = os.Remove

type claimWriter interface {
	WriteAt([]byte, int64) (int, error)
	Sync() error
}

func writeClaim(f claimWriter) error {
	n, err := f.WriteAt([]byte(ownsMark), 0)
	if err != nil {
		return err
	}
	if n != len(ownsMark) {
		return io.ErrShortWrite
	}
	return f.Sync()
}

func readClaim(r io.ReaderAt) (bool, error) {
	mark := make([]byte, len(ownsMark))
	n, err := r.ReadAt(mark, 0)
	if n == len(mark) {
		return string(mark) == ownsMark, nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return false, nil
}

var (
	markRecord = func(f *os.File) error { return writeClaim(f) }
	readMark   = func(f *os.File) (bool, error) { return readClaim(f) }
	removeData = os.Remove
)

var stagingWait = 10 * time.Second

var lockSidecar = filelock.Lock

var downloadName = func() (string, error) {
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	return downloadPrefix + hex.EncodeToString(r[:]), nil
}

var sidecarMade func(data string)

var installStep func(step string)

var errStagingBusy = errors.New("the download staging lock stayed held by another process")

func withStagingLock(fn func() error) error {
	f, err := os.OpenFile(filepath.Join("plugins", stagingLockName), os.O_RDWR|os.O_CREATE, 0o640)
	if err != nil {
		return err
	}
	defer f.Close()
	deadline := time.Now().Add(stagingWait)
	for {
		err = filelock.Lock(f)
		if err == nil {
			break
		}
		if !errors.Is(err, filelock.ErrHeld) {
			return err
		}
		if time.Now().After(deadline) {
			return errStagingBusy
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fn()
}

type stagedDownload struct {
	data string
	lock *os.File
}

func beginDownload() (*stagedDownload, *os.File, error) {
	var d *stagedDownload
	var data *os.File
	err := withStagingLock(func() error {
		for range 8 {
			base, err := downloadName()
			if err != nil {
				return err
			}
			name := filepath.Join("plugins", base)
			if taken(name) || taken(name+downloadLockSuffix) {
				continue
			}
			side, err := os.OpenFile(name+downloadLockSuffix, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			if err != nil {
				return err
			}
			drop := func() { side.Close(); _ = removeRecord(side.Name()) }
			if sidecarMade != nil {
				sidecarMade(name)
			}
			if err := lockSidecar(side); err != nil {
				drop()
				return fmt.Errorf("its owner record could not be locked: %w", err)
			}
			data, err = os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)

			if errors.Is(err, fs.ErrExist) {
				drop()
				continue
			}
			if err != nil {
				drop()
				return err
			}

			if err := markRecord(side); err != nil {
				data.Close()
				if rerr := removeData(name); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {

					side.Close()
					return fmt.Errorf("its owner record could not be written: %w; and its data file %s, made by this attempt, could not be removed: %v", err, filepath.Base(name), rerr)
				}
				drop()
				return fmt.Errorf("its owner record could not be written: %w", err)
			}
			d = &stagedDownload{data: name, lock: side}
			return nil
		}
		return errors.New("no free download name beside the slots")
	})
	if err != nil {
		return nil, nil, err
	}
	return d, data, nil
}

func taken(p string) bool {
	_, err := os.Lstat(p)
	return !errors.Is(err, fs.ErrNotExist)
}

func (d *stagedDownload) retire() error {
	if d == nil || d.lock == nil {
		return nil
	}
	lock := d.lock
	d.lock = nil
	if _, err := os.Lstat(d.data); !errors.Is(err, fs.ErrNotExist) {
		lock.Close()
		return fmt.Errorf("its download %s remains, and its owner record is kept so a later start collects it", filepath.Base(d.data))
	}
	err := withStagingLock(func() error {
		lock.Close()
		if err := removeRecord(lock.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		lock.Close()
		return fmt.Errorf("its download's owner record %s stays until a later start collects it: %w", filepath.Base(lock.Name()), err)
	}
	return nil
}

func collectAbandonedDownloads() {
	if st, err := os.Stat("plugins"); err != nil || !st.IsDir() {
		return
	}

	ours, _ := filepath.Glob(filepath.Join("plugins", downloadPrefix+"*"))
	legacy, _ := filepath.Glob(filepath.Join("plugins", legacyPrefix+"*"))
	if len(ours)+len(legacy) == 0 {
		return
	}
	removed := false
	err := withStagingLock(func() error {
		sides, _ := filepath.Glob(filepath.Join("plugins", downloadPrefix+"*"+downloadLockSuffix))
		owned := map[string]bool{}
		for _, side := range sides {
			data := strings.TrimSuffix(side, downloadLockSuffix)
			owned[data] = true
			if collectOne(side, data) {
				removed = true
			}
		}
		ours, _ := filepath.Glob(filepath.Join("plugins", downloadPrefix+"*"))
		legacy, _ := filepath.Glob(filepath.Join("plugins", legacyPrefix+"*"))
		for _, p := range append(ours, legacy...) {
			if strings.HasSuffix(p, downloadLockSuffix) && strings.HasPrefix(filepath.Base(p), downloadPrefix) || owned[p] {
				continue
			}
			size := "of unknown size"
			if st, err := os.Lstat(p); err == nil {
				size = fmt.Sprintf("%d bytes", st.Size())
			}
			logsink.Warn("plugins.decision", "kept %s beside the slots (%s): a download with no owner record, made by an earlier release or left without one; whose it is cannot be known, so it is not removed", filepath.Base(p), size)
		}
		return nil
	})
	if err != nil {
		logsink.Warn("plugins.error", "downloads a stop abandoned were not looked for at this start, and stay until a later one: %v", err)
		return
	}
	if removed {
		if err := atomicfile.SyncDir("plugins"); err != nil {
			logsink.Warn("plugins.error", "the removal of an abandoned download is not yet durable: %v", err)
		}
	}
}

func collectOne(side, data string) bool {
	f, err := os.OpenFile(side, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		logsink.Warn("plugins.error", "kept %s: its owner record could not be opened, so whose it is cannot be known: %v", filepath.Base(data), err)
		return false
	}
	if err := lockSidecar(f); err != nil {
		f.Close()
		if !errors.Is(err, filelock.ErrHeld) {
			logsink.Warn("plugins.error", "kept %s: its owner record's lock could not be asked, so whose it is cannot be known: %v", filepath.Base(data), err)
		}
		return false
	}
	owning, err := readMark(f)
	if err != nil {
		f.Close()
		logsink.Warn("plugins.error", "kept %s: its owner record could not be read, so whose it is cannot be known: %v", filepath.Base(data), err)
		return false
	}
	st, err := os.Lstat(data)
	switch {
	case errors.Is(err, fs.ErrNotExist):

	case err == nil && !owning:

		logsink.Warn("plugins.decision", "kept %s beside the slots (%d bytes): its owner record never claimed it, so whose it is cannot be known", filepath.Base(data), st.Size())
	case err != nil:
		f.Close()
		logsink.Warn("plugins.error", "kept %s: it could not be looked at: %v", filepath.Base(data), err)
		return false
	case !st.Mode().IsRegular():
		f.Close()
		logsink.Warn("plugins.error", "kept %s: it is not a plain file, and a download is one", filepath.Base(data))
		return false
	default:
		if err := os.Remove(data); err != nil {
			f.Close()
			logsink.Warn("plugins.error", "an abandoned download %s could not be removed, and stays until a later start: %v", filepath.Base(data), err)
			return false
		}
		logsink.Info("plugins.decision", "removed %s, a %d-byte download a stop interrupted before it was installed", filepath.Base(data), st.Size())
	}
	f.Close()
	if err := removeRecord(side); err != nil && !errors.Is(err, fs.ErrNotExist) {
		logsink.Warn("plugins.error", "the owner record %s of a collected download stays: %v", filepath.Base(side), err)
	}
	return true
}
