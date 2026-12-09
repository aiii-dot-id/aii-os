package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func retireBootMarker(dataDir string) (bool, error) {

	return classifyRetire(atomicfile.Replace(
		filepath.Join(dataDir, markerFile),
		filepath.Join(dataDir, retiredMarkerFile)))
}

func classifyRetire(published bool, err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case published:
		return true, fmt.Errorf("boot marker retired but not durably: %w", err)
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

func statRefusal(path string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		if fi, perr := os.Lstat(filepath.Dir(path)); perr == nil && !fi.IsDir() {
			return fmt.Errorf("stat %s: parent %s is not a directory", path, filepath.Dir(path))
		}
		return nil
	}
	return err
}

func rearmBootMarker(dataDir string) (back bool, err error) {

	return atomicfile.Replace(
		filepath.Join(dataDir, retiredMarkerFile),
		filepath.Join(dataDir, markerFile))
}

func RequireSettledBootUpdate(dataDir string) error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the running program to read its update state: %w", err)
	}
	return requireSettledAt(dataDir, exePath)
}

func requireSettledAt(dataDir, exePath string) error {
	r, ok, err := recoveryOf(dataDir, exePath)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if _, err := os.Stat(r.backup); err != nil {
		return statRefusal(r.backup, err)
	}
	marker := filepath.Join(dataDir, markerFile)
	if _, err := os.Stat(marker); err != nil {
		if refusal := statRefusal(marker, err); refusal != nil {
			return refusal
		}
		return ErrBootRecoveryPending
	}
	return nil
}

type AnothersUpdateError struct{ Owner string }

func (e *AnothersUpdateError) Error() string {
	return fmt.Sprintf("the program was updated by the identity whose data is at %s, and that update has not completed a boot", e.Owner)
}

func (e *AnothersUpdateError) Is(target error) bool { return target == ErrBootRecoveryPending }

func UnsettledBesideProgram(dataDir string) error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the running program to read its update state: %w", err)
	}
	return unsettledBesideAt(dataDir, exePath)
}

func unsettledBesideAt(dataDir, exePath string) error {
	if err := requireSettledAt(dataDir, exePath); err != nil {
		return err
	}

	if paths, err := legacyUpdateEntries(dataDir); err != nil {
		return err
	} else if len(paths) > 0 {
		marker := filepath.Join(dataDir, markerFile)
		if _, err := os.Stat(marker); err != nil {
			if refusal := statRefusal(marker, err); refusal != nil {
				return refusal
			}
			return ErrBootRecoveryPending
		}
	}
	tgt, err := targetOf(exePath)
	if err != nil || tgt.bundle {
		return nil
	}
	mine, other, _ := claimOf(dataDir, tgt)
	if mine || other == "" {
		return nil
	}
	if _, err := os.Stat(tgt.backup); err != nil {
		return statRefusal(tgt.backup, err)
	}
	return &AnothersUpdateError{Owner: other}
}

func WriteBootMarker(dataDir string) {
	exePath, err := executablePath()
	if err != nil {

		logsink.Warn("updates.refusal", "cannot locate the running program (%v) — refusing to write boot marker so any pending update retains rollback protection", err)
		return
	}
	writeBootMarkerAtImpl(dataDir, exePath, true)
}

func writeBootMarkerAt(dataDir, exePath string) {
	writeBootMarkerAtImpl(dataDir, exePath, false)
}

func writeBootMarkerAtImpl(dataDir, exePath string, enforceReal bool) {
	if exePath == "" {
		logsink.Warn("updates.refusal", "running program path is empty — refusing to write boot marker")
		return
	}
	tgt, err := targetOf(exePath)
	if err != nil {
		logsink.Warn("updates.refusal", "%v — refusing to write boot marker so any update record beside it stays untouched", err)
		return
	}

	var lockHeld bool
	var releaseShared func()
	if tgt.lock != "" {
		release, lerr := rlockTarget(tgt)
		if errors.Is(lerr, ErrAlreadyApplying) {
			logsink.Info("updates.decision", "boot marker skipped while an update holds the lock — %v; leaving marker and update state untouched", lerr)
			return
		}
		if lerr != nil {
			if _, present, rerr := readRecord(tgt.record); present || rerr != nil {
				logsink.Warn("updates.refusal", "boot marker skipped — cannot lock %s while update record stands (%v)", tgt.path, lerr)
				return
			}
		} else {
			lockHeld = true
			releaseShared = release
		}
	}
	unlockShared := func() {
		if releaseShared != nil {
			releaseShared()
			releaseShared = nil
		}
	}
	defer unlockShared()

	if okImg, imgErr := checkRunningImage(tgt, enforceReal); imgErr != nil || !okImg {
		if imgErr != nil {
			logsink.Warn("updates.refusal", "boot marker refused — cannot verify running image against %s (%v)", tgt.exe, imgErr)
		} else {
			logsink.Warn("updates.refusal", "boot marker refused — this process's launched image no longer matches %s on disk", tgt.exe)
		}
		return
	}
	diskHash, err := imageHash(tgt.path)
	if err != nil || diskHash == "" {
		logsink.Warn("updates.refusal", "boot marker refused — cannot hash %s (%v)", tgt.path, err)
		return
	}
	mine, other, claimErr := claimOf(dataDir, tgt)
	pend, present, recErr := readRecord(tgt.record)
	activeSwap := mine && claimErr == nil && present && recErr == nil && tgt.hasBackupOrRefusal()
	if session, hasSession := lookupBootSession(dataDir, tgt.path); hasSession {
		if session.uncertain || session.targetHash == "" || diskHash != session.targetHash {
			logsink.Warn("updates.refusal", "boot marker refused — target image %s changed since boot start (or boot image could not be verified); leaving update state untouched", tgt.path)
			return
		}
		if activeSwap && pend.SwapID != "" && pend.SwapID != session.swapID {
			logsink.Warn("updates.refusal", "boot marker refused — pending swap %s does not match this boot's captured swap %s; leaving update state untouched", pend.SwapID, session.swapID)
			return
		}
	}
	legacyPaths, legacyErr := legacyUpdateEntries(dataDir)
	needsLegacy := legacyErr != nil || len(legacyPaths) > 0

	payload := bootMarkerPayload{NewSHA256: diskHash}
	if activeSwap {
		payload.SwapID = pend.SwapID
	}
	rawMarker, err := json.Marshal(payload)
	if err != nil {
		logsink.Warn("updates.error", "could not encode boot marker: %v", err)
		return
	}

	if err := writeFileAtomic(filepath.Join(dataDir, markerFile), rawMarker, 0o644); err != nil {

		logsink.Warn("updates.error", "could not write boot marker: %v", err)
		return
	}

	os.Remove(filepath.Join(dataDir, retiredMarkerFile))
	if !lockHeld {
		if needsLegacy {
			retireLegacyUpdate(dataDir, exePath, true)
		}
		recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash})
		return
	}
	if !mine && !needsLegacy {
		if other != "" {
			logsink.Info("updates.decision", "the update of %s was applied by the identity whose data is at %s — this healthy boot leaves its backup and record alone; that identity's boot settles them", tgt.path, other)
		}
		recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash})
		return
	}

	unlockShared()
	settleSharedBootMarker(dataDir, exePath, tgt, enforceReal, diskHash, activeSwap, pend.SwapID, needsLegacy)
}

func settleSharedBootMarker(dataDir, exePath string, tgt target, enforceReal bool, diskHash string, wasActiveSwap bool, capturedSwapID string, needsLegacy bool) {
	release, lerr := lockTargetBounded(tgt)
	if errors.Is(lerr, ErrAlreadyApplying) {
		logsink.Info("updates.decision", "boot marker written, but shared update settlement skipped while another holder stands — %v; leaving update state for the next boot", lerr)
		return
	}
	if lerr != nil {
		logsink.Warn("updates.refusal", "boot marker written, but cannot lock %s exclusively to settle update state (%v)", tgt.path, lerr)
		return
	}
	defer release()

	if okImg, imgErr := checkRunningImage(tgt, enforceReal); imgErr != nil || !okImg {
		if imgErr != nil {
			logsink.Warn("updates.refusal", "shared update settlement refused — cannot verify running image against %s (%v)", tgt.exe, imgErr)
		} else {
			logsink.Warn("updates.refusal", "shared update settlement refused — this process's launched image no longer matches %s on disk", tgt.exe)
		}
		return
	}
	reHash, err := imageHash(tgt.path)
	if err != nil || reHash == "" || reHash != diskHash {
		logsink.Warn("updates.refusal", "shared update settlement refused — target image %s changed before exclusive settlement", tgt.path)
		return
	}
	mine, other, claimErr := claimOf(dataDir, tgt)
	pend, present, recErr := readRecord(tgt.record)
	if claimErr != nil || recErr != nil {
		logsink.Warn("updates.refusal", "shared update settlement refused — cannot re-read update record beside %s", tgt.path)
		return
	}
	activeSwap := mine && present && tgt.hasBackupOrRefusal()
	if activeSwap && (!wasActiveSwap || (pend.SwapID != "" && pend.SwapID != capturedSwapID)) {
		logsink.Warn("updates.refusal", "shared update settlement refused — pending swap on %s changed before exclusive settlement", tgt.path)
		return
	}
	if needsLegacy {
		retireLegacyUpdate(dataDir, exePath, true)
	}
	if !mine {
		if other != "" {
			logsink.Info("updates.decision", "the update of %s was applied by the identity whose data is at %s — this healthy boot leaves its backup and record alone; that identity's boot settles them", tgt.path, other)
		}
		recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash})
		return
	}
	r := recovery{dataDir: dataDir, backup: tgt.backup, record: tgt.record, tgt: tgt}
	if !activeSwap {

		r.settleNoBackupRecord()
		recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash})
		return
	}

	noteIncomplete(tgt, pend)
	if cut, err := r.settleCutOff(pend); err != nil {
		logsink.Warn("updates.error", "this healthy boot could not put back what a cut-off update had written beside %s: %v — its backups and record are kept, and the next healthy boot tries again", tgt.path, err)
		return
	} else if cut {
		logsink.Info("updates.decision", "an update of %s was cut off before its binary was published — what it had written beside it is put back", tgt.path)
	}
	if keptForTheOperator(tgt, pend) {
		r.keepForTheOperator()
		recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash})
		return
	}
	restored := isRestoredAfterRollback(pend, diskHash)
	if !restored && pend.NewSHA256 != "" && diskHash != pend.NewSHA256 {
		if err := markAbortedPrePublish(r.record, &pend); err != nil {
			logsink.Warn("updates.error", "this healthy boot could not mark %s aborted before retiring backups: %v", r.record, err)
			return
		}
	}
	if err := withdrawSwapBackups(tgt, pend); err != nil {
		logsink.Warn("updates.error", "this healthy boot could not retire its backups of %s: %v", tgt.path, err)
		return
	}
	if restored {
		r.settleRestoredRecord(pend)
	} else {
		r.settleCarriedBarsOnly(pend)
	}
	recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash})
}

func CheckRollback(dataDir string) string {
	exePath, err := executablePath()
	if err != nil {
		logsink.Warn("updates.refusal", "rollback check skipped — cannot locate running binary: %v", err)
		return ""
	}
	return checkRollbackAtImpl(dataDir, exePath, true)
}

func RollbackArmed(dataDir string) bool {
	exePath, err := os.Executable()
	if err != nil {
		exePath = ""
	}
	return rollbackArmedAt(dataDir, exePath)
}

func rollbackArmedAt(dataDir, exePath string) bool {
	r, ok, _ := recoveryOf(dataDir, exePath)
	if !ok {
		return false
	}
	if _, err := os.Stat(r.backup); err != nil {
		return false
	}
	markerPath := filepath.Join(dataDir, markerFile)
	if _, err := os.Stat(markerPath); err == nil || statRefusal(markerPath, err) != nil {
		return false
	}
	pend, present, err := readRecord(r.record)
	return present && err == nil && pend.rollbackCommitted()
}
