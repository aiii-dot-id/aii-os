package updates

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func legacyUpdateEntries(dir string) ([]string, error) {
	var paths []string
	for _, name := range []string{previousFile, pendingFile} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			if err := statRefusal(path, err); err != nil {
				return nil, err
			}
			continue
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return nil, fmt.Errorf("earlier updater entry %s is neither a file nor a link", path)
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func retireLegacyUpdate(dir, exePath string, healthy bool) {
	paths, err := legacyUpdateEntries(dir)
	if err != nil {
		logsink.Warn("updates.refusal", "cannot inspect earlier updater files: %v", err)
		return
	}
	if len(paths) == 0 {
		return
	}

	tgt, pend, err := legacyCompanionRecord(dir, exePath)
	if err != nil {
		logsink.Warn("updates.refusal", "cannot inspect the earlier update for companion installation: %v; keeping its files for the next boot", err)
		return
	}
	if tgt.incomplete != "" {
		if !healthy {
			return
		}
		running, err := imageHash(tgt.exe)
		if err != nil {
			logsink.Warn("updates.refusal", "cannot check which program the earlier updater installed: %v; keeping its files for the next boot", err)
			return
		}
		if running == pend.NewSHA256 && noteIncomplete(tgt, pend) != nil {
			logsink.Warn("updates.refusal", "the earlier updater files remain in place; a later healthy boot will retry the companion-install note")
			return
		}
	}
	kept, err := os.MkdirTemp(dir, "retired-update-")
	if err != nil {
		logsink.Warn("updates.refusal", "cannot set aside earlier updater files: %v", err)
		return
	}
	var moved []string
	for _, from := range paths {
		to := filepath.Join(kept, filepath.Base(from))
		published, moveErr := atomicfile.Replace(from, to)
		if published {
			moved = append(moved, to)
		}
		if moveErr != nil {
			err = moveErr
			break
		}
	}
	if len(moved) == 0 {
		_ = os.Remove(kept)
	} else {
		logsink.Warn("updates.decision", "Earlier updater files were set aside at %s. The installed program was left in place. Use Updates to install a verified release.", strings.Join(moved, " and "))

		if syncErr := atomicfile.SyncDir(dir); err == nil {
			err = syncErr
		}
	}
	if err != nil {
		logsink.Warn("updates.refusal", "retiring earlier updater files did not finish: %v; the next boot checks again", err)
	}
}

func legacyCompanionRecord(dir, exePath string) (target, updatePending, error) {
	path := filepath.Join(dir, pendingFile)
	info, err := os.Lstat(path)
	if err != nil {
		return target{}, updatePending{}, statRefusal(path, err)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return target{}, updatePending{}, nil
	}
	raw, err := atomicfile.ReadFile(path)
	if err != nil {
		return target{}, updatePending{}, err
	}
	var pend updatePending
	if json.Unmarshal(raw, &pend) != nil || len(pend.NewSHA256) != 64 || pend.Owner != "" || len(pend.Beside) != 0 {
		return target{}, updatePending{}, nil
	}
	if exePath == "" {
		return target{}, updatePending{}, fmt.Errorf("cannot identify the running program")
	}
	tgt, err := targetOf(exePath)
	if err != nil || tgt.incomplete == "" {
		return target{}, updatePending{}, err
	}
	if _, err := os.Lstat(tgt.record); err == nil || !os.IsNotExist(err) {
		return target{}, updatePending{}, err
	}
	return tgt, pend, nil
}
