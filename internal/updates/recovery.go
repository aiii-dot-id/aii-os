package updates

import (
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"os"
	"path/filepath"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

type recovery struct {
	dataDir        string
	backup, record string
	tgt            target
}

func recoveryOf(dataDir, exePath string) (r recovery, ok bool, err error) {
	tgt, terr := targetOf(exePath)
	if terr != nil {
		return recovery{}, false, terr
	}
	mine, _, err := claimOf(dataDir, tgt)
	if !mine {
		return recovery{}, false, err
	}
	return recovery{dataDir: dataDir, backup: tgt.backup, record: tgt.record, tgt: tgt}, true, nil
}

func claimOf(dataDir string, tgt target) (mine bool, other string, err error) {
	p, present, err := readClaim(tgt.record)
	if !present {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("the update record %s cannot be read (%v) — no identity can be shown to own it, so no boot rolls it back or retires it, and it refuses every update of %s until it is removed by hand", tgt.record, err, tgt.path)
	}
	me, err := ownerOf(dataDir)
	if err != nil {
		return false, "", fmt.Errorf("cannot name this identity's data directory (%v) — the update record %s is left untouched", err, tgt.record)
	}
	if p.Owner != me {
		return false, p.Owner, nil
	}
	return true, "", nil
}

func checkRollbackAt(dataDir, exePath string) string {
	return checkRollbackAtImpl(dataDir, exePath, false)
}

func checkRollbackAtImpl(dataDir, exePath string, enforceReal bool) string {

	if _, err := os.Stat(exePath); err == nil {
		_ = os.Remove(exePath + ".old")
	}

	platform, _ := hostTarget()
	for i, p := range ShippedPrograms(platform) {
		if i > 0 {
			bp := filepath.Join(filepath.Dir(exePath), p.Name)
			if _, err := os.Stat(bp); err == nil {
				_ = os.Remove(bp + ".old")
			}
		}
	}

	retireLegacyUpdate(dataDir, exePath, false)
	r, ok, err := recoveryOf(dataDir, exePath)
	if ok {
		return settleLocked(dataDir, exePath, r.tgt, false, enforceReal)
	}
	if err != nil {
		logsink.Warn("updates.refusal", "rollback check: %v", err)
		return ""
	}

	if tgt, terr := targetOf(exePath); terr == nil && tgt.path != "" {
		captureBootSession(dataDir, tgt, enforceReal)
	}
	return ""
}

func captureBootSession(dataDir string, tgt target, enforceReal bool) {
	var release func()
	if tgt.lock != "" {
		var lerr error
		release, lerr = rlockTarget(tgt)
		if errors.Is(lerr, ErrAlreadyApplying) {
			recordBootSession(dataDir, tgt.path, bootSession{uncertain: true})
			return
		}
		if lerr != nil {
			if _, present, rerr := readRecord(tgt.record); present || rerr != nil {
				recordBootSession(dataDir, tgt.path, bootSession{uncertain: true})
				return
			}
		} else {
			defer release()
		}
	}
	okImg, imgErr := checkRunningImage(tgt, enforceReal)
	if imgErr != nil || !okImg {
		recordBootSession(dataDir, tgt.path, bootSession{uncertain: true})
		return
	}
	diskHash, hashErr := imageHash(tgt.path)
	if hashErr != nil || diskHash == "" {
		recordBootSession(dataDir, tgt.path, bootSession{uncertain: true})
		return
	}
	recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash})
}

func settleLocked(dataDir, exePath string, tgt target, uncounted, enforceReal bool) string {
	if tgt.path != "" {
		release, err := lockTarget(tgt)
		if errors.Is(err, ErrAlreadyApplying) {
			logsink.Info("updates.decision", "rollback check deferred — %v; this boot leaves the update state as it is, and the next boot settles it", err)
			return ""
		}
		if err != nil {
			logsink.Warn("updates.refusal", "rollback check deferred — %v; the update state is left as it is, and the next boot tries again", err)
			return ""
		}
		defer release()
	}

	if okImg, imgErr := checkRunningImage(tgt, enforceReal); imgErr != nil || !okImg {
		recordBootSession(dataDir, tgt.path, bootSession{uncertain: true})
		if imgErr != nil {
			logsink.Warn("updates.refusal", "rollback check skipped — cannot verify running image against %s (%v); leaving update state untouched", tgt.exe, imgErr)
		} else {
			logsink.Warn("updates.refusal", "rollback check skipped — this process's launched image no longer matches %s on disk; leaving update state untouched", tgt.exe)
		}
		return ""
	}
	r, ok, err := recoveryOf(dataDir, exePath)
	switch {
	case err != nil:
		logsink.Warn("updates.refusal", "rollback check: %v", err)
		return ""
	case !ok:
		diskHash, hashErr := imageHash(tgt.path)
		recordBootSession(dataDir, tgt.path, bootSession{targetHash: diskHash, uncertain: hashErr != nil || diskHash == ""})
		return ""
	case r.tgt != tgt:
		recordBootSession(dataDir, tgt.path, bootSession{uncertain: true})
		logsink.Warn("updates.refusal", "rollback check deferred — the running program resolved to %s, then to %s; the update state is left as it is, and the next boot tries again", tgt.path, r.tgt.path)
		return ""
	}
	pend, present, rerr := readRecord(r.record)
	diskHash, hashErr := imageHash(tgt.path)
	swapID := ""
	if present && rerr == nil && tgt.hasBackupOrRefusal() {
		swapID = pend.SwapID
	}
	recordBootSession(dataDir, tgt.path, bootSession{
		swapID:     swapID,
		targetHash: diskHash,
		uncertain:  hashErr != nil || diskHash == "",
	})
	return r.settle(uncounted)
}

func RollBackUnsettled(dataDir string) string {
	exePath, err := executablePath()
	if err != nil {
		logsink.Warn("updates.refusal", "rollback skipped — cannot locate running binary: %v", err)
		return ""
	}
	return rollBackUnsettledAtImpl(dataDir, exePath, true)
}

func rollBackUnsettledAt(dataDir, exePath string) string {
	return rollBackUnsettledAtImpl(dataDir, exePath, false)
}

func rollBackUnsettledAtImpl(dataDir, exePath string, enforceReal bool) string {
	retireLegacyUpdate(dataDir, exePath, false)
	r, ok, err := recoveryOf(dataDir, exePath)
	if err != nil {
		logsink.Warn("updates.refusal", "rollback: %v", err)
		return ""
	}
	if !ok {
		return ""
	}
	return settleLocked(dataDir, exePath, r.tgt, true, enforceReal)
}

func (r recovery) settle(uncounted bool) string {
	markerPath := filepath.Join(r.dataDir, markerFile)

	if _, err := os.Stat(r.backup); err != nil {
		if refusal := statRefusal(r.backup, err); refusal != nil {

			logsink.Warn("updates.refusal", "rollback check cannot stat %s: %v — leaving update state untouched", r.backup, refusal)
			return ""
		}

		r.settleNoBackupRecord()
		return ""
	}
	if _, err := os.Stat(markerPath); err == nil {

		pend, present, rerr := readRecord(r.record)
		if !present || rerr != nil {
			logsink.Warn("updates.refusal", "the update record %s became unreadable (%v) — leaving update state untouched", r.record, rerr)
			return ""
		}
		if keptForTheOperator(r.tgt, pend) {
			r.keepForTheOperator()
			return ""
		}
		covered, cerr := bootMarkerCovers(markerPath, r.tgt, pend)
		if cerr != nil {
			logsink.Warn("updates.refusal", "rollback check could not validate boot marker %s (%v) — leaving update state untouched", markerPath, cerr)
			return ""
		}
		if covered {
			r.settleCoveredMarker(pend)
			return ""
		}
		logsink.Warn("updates.decision", "existing boot marker %s does not certify swap %q — treating update as unproven", markerPath, pend.Version)
	} else if refusal := statRefusal(markerPath, err); refusal != nil {

		logsink.Warn("updates.refusal", "rollback check cannot stat %s: %v — leaving update state untouched", markerPath, refusal)
		return ""
	}

	pend, present, err := readRecord(r.record)
	if !present || err != nil {

		logsink.Warn("updates.refusal", "the update record %s became unreadable (%v) — leaving update state untouched", r.record, err)
		return ""
	}
	if pend.Phase == phaseAbortedPrePublish {
		r.settleInterruptedPrePublish(pend)
		return ""
	}

	if !pend.rollbackCommitted() && !uncounted {
		r.settleFirstBoot(pend)
		return ""
	}

	return r.rollback(pend)
}

func (r recovery) settleCoveredMarker(pend updatePending) {
	have, herr := readImageHash(r.tgt.path)
	if herr != nil {
		logsink.Warn("updates.refusal", "rollback check could not hash %s while settling covered boot marker (%v) — leaving update state untouched", r.tgt.path, herr)
		return
	}
	if _, err := r.settleCutOff(pend); err != nil {
		logsink.Warn("updates.error", "rollback check could not restore cut-off companion beside %s while settling covered boot marker (%v) — keeping backups and record for retry", r.tgt.path, err)
		return
	}
	restored := isRestoredAfterRollback(pend, have)
	if !restored && pend.NewSHA256 != "" && have != pend.NewSHA256 {
		if err := markAbortedPrePublish(r.record, &pend); err != nil {
			logsink.Warn("updates.error", "rollback check could not mark %s aborted while settling covered boot marker (%v) — keeping backups and record for retry", r.record, err)
			return
		}
	}
	if err := withdrawSwapBackups(r.tgt, pend); err != nil {
		logsink.Warn("updates.error", "rollback check could not retire swap backups for %s (%v) — keeping update record %s for retry", r.tgt.path, err, r.record)
		return
	}
	if restored {
		r.settleRestoredRecord(pend)
	} else {
		r.settleCarriedBarsOnly(pend)
	}
}

func (r recovery) settleFirstBoot(pend updatePending) {
	have, herr := readImageHash(r.tgt.path)
	if herr != nil {
		logsink.Warn("updates.refusal", "rollback check could not hash %s before counting first boot (%v) — leaving update state untouched", r.tgt.path, herr)
		return
	}
	if pend.BackupSHA256 != "" && pend.NewSHA256 != "" && pend.BackupSHA256 != pend.NewSHA256 {
		if have == pend.BackupSHA256 {
			r.settleInterruptedPrePublish(pend)
			return
		}
		if have != pend.NewSHA256 {
			if err := markAbortedPrePublish(r.record, &pend); err != nil {
				logsink.Warn("updates.error", "rollback check could not mark %s aborted for operator repair (%v) — keeping backups and record for retry", r.record, err)
				return
			}
			if err := withdrawSwapBackups(r.tgt, pend); err != nil {
				logsink.Warn("updates.error", "rollback check could not retire swap backups for %s (%v) — keeping update record %s for retry", r.tgt.path, err, r.record)
				return
			}
			r.settleCarriedBarsOnly(pend)
			return
		}
	}

	pend.Attempts = 1
	if pend.At.IsZero() {
		pend.At = time.Now().UTC()
	}
	if err := writeRecord(r.record, pend); err != nil {
		logsink.Warn("updates.error", "could not record first boot attempt: %v", err)
	}
}

func (r recovery) rollback(pend updatePending) string {
	exePath := r.tgt.exe
	if exePath == "" {
		logsink.Warn("updates.refusal", "ROLLBACK DEFERRED \u2014 the running program could not be resolved; the backup %s and its record are kept, and the next boot tries again", r.backup)
		return ""
	}

	if ok, why := canStageBesideAt(r.tgt.path); !ok {
		logsink.Warn("updates.refusal", "ROLLBACK DEFERRED — %s; the previous binary is kept at %s (restore it with your package manager, or from data/backups/)", why, r.backup)
		return ""
	}
	if r.tgt.bundle {
		return r.exchangeBack(pend)
	}

	prevBytes, err := atomicfile.ReadFile(r.backup)
	if err != nil {
		logsink.Error("updates.error", "ROLLBACK FAILED — cannot read backup binary: %v", err)
		return ""
	}

	if pend.BackupSHA256 != "" && sha256hex(prevBytes) != pend.BackupSHA256 {
		logsink.Error("updates.refusal", "ROLLBACK REFUSED — backup hashes to %.12s, swap recorded %.12s; the backup is not a backup, and the current binary stays",
			sha256hex(prevBytes), pend.BackupSHA256)
		return ""
	}

	if pend.NewSHA256 != "" {
		curHash, err := readImageHash(exePath)
		if err != nil {
			logsink.Error("updates.error", "ROLLBACK FAILED — cannot read %s: %v; the backups and the record are kept, and the next boot tries again", exePath, err)
			return ""
		}
		if curHash != pend.NewSHA256 {
			if !pend.rollbackCommitted() && pend.BackupSHA256 != "" && pend.BackupSHA256 != pend.NewSHA256 && curHash == pend.BackupSHA256 {
				r.settleInterruptedPrePublish(pend)
				return ""
			}
			cut, err := r.settleCutOff(pend)
			if err != nil {
				logsink.Error("updates.error", "ROLLBACK FAILED — %v; the backups and the record are kept, and the next boot tries again", err)
				return ""
			}
			if cut {
				logsink.Info("updates.decision", "rollback: the update was cut off before its binary was published — what it had written beside it is put back; retiring update state")
			} else {
				logsink.Info("updates.decision", "rollback skipped — the binary changed since the update (operator repair); retiring update state")
			}
			restoredPrev := isRestoredAfterRollback(pend, curHash)
			if !restoredPrev {
				if err := markAbortedPrePublish(r.record, &pend); err != nil {
					logsink.Warn("updates.error", "rollback check could not mark %s aborted (%v) — keeping backups and record for retry", r.record, err)
					return ""
				}
			}
			if err := withdrawSwapBackups(r.tgt, pend); err != nil {
				if restoredPrev {
					_ = r.recordFailedOutcome(pend, false)
				}
				logsink.Warn("updates.error", "rollback check could not retire swap backups for %s (%v) — keeping update record %s for retry", r.tgt.path, err, r.record)
				return ""
			}
			if restoredPrev {
				r.settleRestoredRecord(pend)
			} else {
				r.settleCarriedBarsOnly(pend)
			}
			return ""
		}
	}
	if !r.markRollbackStarted(&pend) {
		return ""
	}

	if err := r.restoreBeside(pend); err != nil {
		logsink.Error("updates.error", "ROLLBACK FAILED — %v; the backups and the record are kept, and the next boot tries again", err)
		return ""
	}

	tmpRestore, err := stageFileDurably(exePath, prevBytes, 0o755)
	if err != nil {
		logsink.Error("updates.error", "ROLLBACK FAILED — cannot stage previous binary: %v", err)
		return ""
	}
	restored, rerr := atomicfile.ReplaceExecutable(tmpRestore, exePath)
	if rerr != nil && !restored {
		os.Remove(tmpRestore)
		logsink.Error("updates.error", "ROLLBACK FAILED — cannot restore previous binary: %v", rerr)
		return ""
	}
	if rerr != nil {

		logsink.Error("updates.error", "ROLLBACK restored the previous binary but could not make the directory entry durable — keeping the backup: %v", rerr)
		return r.backup
	}

	if werr := withdrawSwapBackups(r.tgt, pend); werr != nil {
		_ = r.recordFailedOutcome(pend, false)
		logsink.Warn("updates.error", "ROLLBACK restored the previous binary but could not withdraw backups (%v) — keeping %s for retry", werr, r.record)
		return r.backup
	}
	r.settleRestoredRecord(pend)
	logsink.Warn("updates.end", "ROLLBACK — restored previous binary (update failed to boot)")
	return r.backup
}

func isRestoredAfterRollback(pend updatePending, diskHash string) bool {
	return pend.rollbackCommitted() &&
		pend.BackupSHA256 != "" &&
		pend.BackupSHA256 != pend.NewSHA256 &&
		diskHash == pend.BackupSHA256
}

func (r recovery) settleInterruptedPrePublish(pend updatePending) {
	if _, err := r.settleCutOff(pend); err != nil {
		logsink.Error("updates.error", "pre-publish recovery failed — %v; the backups and the record are kept, and the next boot tries again", err)
		return
	}
	if err := markAbortedPrePublish(r.record, &pend); err != nil {
		logsink.Warn("updates.error", "pre-publish recovery could not mark %s aborted (%v) — keeping backups and record for retry", r.record, err)
		return
	}
	if err := withdrawSwapBackups(r.tgt, pend); err != nil {
		logsink.Warn("updates.error", "pre-publish recovery could not retire swap backups for %s (%v) — keeping update record %s for retry", r.tgt.path, err, r.record)
		return
	}
	r.settleCarriedBarsOnly(pend)
}

func (r recovery) markRollbackStarted(pend *updatePending) bool {
	if pend.rollbackCommitted() {
		return true
	}
	marked := *pend
	marked.Phase = phaseRollbackStarted
	if err := writeRecord(r.record, marked); err != nil {
		logsink.Error("updates.error", "ROLLBACK REFUSED — cannot persist rollback_started in %s (%v); leaving image, companions, and failed-release bars unchanged", r.record, err)
		return false
	}
	pend.Phase = phaseRollbackStarted
	return true
}

func (r recovery) settleRestoredRecord(pend updatePending) {
	outcome := r.recordFailedOutcome(pend, true)
	if outcome == failedBarNone || outcome == failedBarWritten {
		_ = os.Remove(r.record)
	}
}

func keptForTheOperator(tgt target, pend updatePending) bool {
	return tgt.bundle && pend.Version == ""
}

func (r recovery) keepForTheOperator() {
	if err := withdraw(r.record); err != nil {
		logsink.Warn("updates.error", "the update of %s was installed by an earlier release; its record could not be retired: %v", r.tgt.path, err)
		return
	}
	logsink.Info("updates.decision", "the update of %s was installed by an earlier release, which kept no count of its boots: it is not rolled back, and the app it replaced is kept at %s until the next update replaces it", r.tgt.path, r.backup)
}

func PreviousKept() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return previousKeptAt(exe)
}

func previousKeptAt(exePath string) string {
	tgt, err := targetOf(exePath)
	if err != nil || !tgt.bundle {
		return ""
	}
	if _, err := os.Stat(tgt.record); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if fi, err := os.Stat(tgt.backup); err != nil || !fi.IsDir() {
		return ""
	}
	return tgt.backup
}

func (r recovery) settleCutOff(pend updatePending) (cut bool, err error) {
	if r.tgt.bundle || r.tgt.exe == "" || len(pend.Beside) == 0 || pend.BackupSHA256 == "" || pend.BackupSHA256 == pend.NewSHA256 {
		return false, nil
	}
	have, herr := readImageHash(r.tgt.exe)
	if herr != nil {
		return false, fmt.Errorf("hash %s before beside recovery: %w", r.tgt.exe, herr)
	}
	if have != pend.BackupSHA256 {
		return false, nil
	}
	return true, r.restoreBeside(pend)
}

var (
	readBesideFile   = func(path string) ([]byte, error) { return atomicfile.ReadFile(path) }
	removeBesideFile = os.Remove
)

func (r recovery) restoreBeside(pend updatePending) error {
	for _, b := range pend.Beside {
		if b.Name == "" || b.Name != filepath.Base(b.Name) {
			logsink.Warn("updates.refusal", "rollback: the update record names %q beside the binary, which is not a file name — left alone", b.Name)
			continue
		}
		path := filepath.Join(filepath.Dir(r.tgt.exe), b.Name)
		cur, err := readBesideFile(path)

		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("cannot read %s beside the binary: %w", b.Name, err)
			}
			if b.BackupSHA256 == "" {
				continue
			}
		} else if sha256hex(cur) != b.NewSHA256 {
			logsink.Info("updates.decision", "rollback: %s is not the file the update installed (changed or removed since) — left as it is", b.Name)
			continue
		}
		if b.BackupSHA256 == "" {
			if err := removeBesideFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("cannot remove %s beside the binary: %w", b.Name, err)
			}
			continue
		}
		prev, err := readBesideFile(besideBackup(r.tgt, b.Name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				logsink.Error("updates.refusal", "rollback: what was kept of %s is missing (%v) — the update's %s stays", b.Name, err, b.Name)
				continue
			}
			return fmt.Errorf("cannot read backup of %s beside the binary: %w", b.Name, err)
		}
		if sha256hex(prev) != b.BackupSHA256 {
			logsink.Error("updates.refusal", "rollback: what was kept of %s is not what the swap recorded — the update's %s stays", b.Name, b.Name)
			continue
		}
		if err := installBeside(path, prev); err != nil {
			return fmt.Errorf("cannot restore %s beside the binary: %w", b.Name, err)
		}
	}
	return nil
}
