package updates

import (
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/filelock"
)

const (
	phaseAbortedPrePublish = "aborted_pre_publish"

	phaseRollbackStarted = "rollback_started"
)

type updatePending struct {
	Attempts int `json:"attempts"`

	Phase string `json:"phase,omitempty"`

	BackupSHA256 string `json:"backup_sha256"`

	NewSHA256 string `json:"new_sha256"`

	Version string `json:"version,omitempty"`

	Owner string `json:"owner,omitempty"`

	Beside []besideSwap `json:"beside,omitempty"`

	SwapID string `json:"swap_id,omitempty"`

	CarriedFailed []failedUpdate `json:"carried_failed,omitempty"`

	At time.Time `json:"at,omitempty"`
}

func (p updatePending) rollbackCommitted() bool {
	return p.Phase != phaseAbortedPrePublish && (p.Attempts >= 1 || p.Phase == phaseRollbackStarted)
}

type besideSwap struct {
	Name string `json:"name"`

	BackupSHA256 string `json:"backup_sha256,omitempty"`

	NewSHA256 string `json:"new_sha256"`
}

type standing struct {
	there bool
	data  []byte
}

func besideBackup(tgt target, name string) string {
	return filepath.Join(filepath.Dir(tgt.path), "."+name+".previous")
}

func besideBackups(tgt target, pend updatePending) []string {
	if tgt.path == "" || tgt.bundle {
		return nil
	}
	platform, _ := hostTarget()
	names := installedBeside(platform)
	for _, b := range pend.Beside {
		if !slices.Contains(names, b.Name) && b.Name == filepath.Base(b.Name) && b.Name != "" {
			names = append(names, b.Name)
		}
	}
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = besideBackup(tgt, name)
	}
	return paths
}

func withdrawSwapBackups(tgt target, pend updatePending) error {
	var errs []error
	for _, path := range besideBackups(tgt, pend) {
		errs = append(errs, withdraw(path))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return withdrawBackup(tgt)
}

func withdrawSwap(tgt target, pend updatePending) error {
	if err := withdrawSwapBackups(tgt, pend); err != nil {
		return err
	}
	return withdraw(tgt.record)
}

func withdrawBackup(tgt target) error {
	if !tgt.bundle {
		return withdraw(tgt.backup)
	}
	if err := os.RemoveAll(tgt.backup); err != nil {
		return fmt.Errorf("could not withdraw %s: %w", tgt.backup, err)
	}
	return nil
}

type target struct {
	path   string
	exe    string
	bundle bool
	lock   string
	record string
	backup string
	failed string

	highest string

	incomplete string
}

func targetOf(exePath string) (target, error) {
	if exePath == "" {

		return target{}, errors.New("the running program's path is unknown")
	}
	exe, err := resolveLinks(exePath)
	if err != nil {
		return target{}, fmt.Errorf("resolve the running program %s: %w", exePath, err)
	}
	return targetAt(exe), nil
}

func Program() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate the running program: %w", err)
	}
	tgt, err := targetOf(exe)
	if err != nil {
		return "", err
	}
	return tgt.path, nil
}

func Leftovers(exe string) []string {
	t := targetAt(exe)
	names := []string{t.lock, t.record, t.backup, t.failed, t.highest}
	if t.incomplete != "" {
		names = append(names, t.incomplete)
	}
	return append(names, besideBackups(t, updatePending{})...)
}

func stageStem(target string) string { return "." + filepath.Base(target) + ".stage-" }

func Beside() (files, stems []string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, fmt.Errorf("locate the running program: %w", err)
	}
	tgt, err := targetOf(exe)
	if err != nil {
		return nil, nil, err
	}
	files = Leftovers(tgt.exe)
	dir := filepath.Dir(tgt.path)
	if tgt.bundle {
		return files, []string{filepath.Join(dir, bundleStagePrefix)}, nil
	}
	stems = []string{filepath.Join(dir, stageStem(tgt.path))}
	platform, _ := hostTarget()
	for _, name := range installedBeside(platform) {
		files = append(files, filepath.Join(dir, name))
		stems = append(stems, filepath.Join(dir, stageStem(name)))
	}
	return files, stems, nil
}

func targetAt(exe string) target {
	if app, ok := bundleRoot(exe); ok {
		dir := filepath.Dir(app)
		return target{path: app, exe: exe, bundle: true,
			lock:    filepath.Join(dir, ".aii-os-update.lock"),
			record:  filepath.Join(dir, ".aii-os-update.json"),
			backup:  filepath.Join(dir, previousBundleName),
			failed:  filepath.Join(dir, ".aii-os-update.failed.json"),
			highest: filepath.Join(dir, ".aii-os-update.highest.json")}
	}
	dir, base := filepath.Split(exe)
	return target{path: exe, exe: exe,
		lock:       filepath.Join(dir, "."+base+".update.lock"),
		record:     filepath.Join(dir, "."+base+".update.json"),
		backup:     filepath.Join(dir, "."+base+".previous"),
		failed:     filepath.Join(dir, "."+base+".update.failed.json"),
		highest:    filepath.Join(dir, "."+base+".update.highest.json"),
		incomplete: filepath.Join(dir, "."+base+".update.incomplete.json")}
}

type failedUpdate struct {
	Version   string    `json:"version"`
	NewSHA256 string    `json:"new_sha256"`
	At        time.Time `json:"at"`

	Cause string `json:"cause,omitempty"`

	Also []failedUpdate `json:"also,omitempty"`

	CarriedFailed []failedUpdate `json:"carried_failed,omitempty"`
}

type FailedHereError struct {
	Version, NewSHA256 string
	At                 time.Time
	Cause              string
	RecordPath         string
}

func (e *FailedHereError) Error() string {
	switch e.Cause {
	case rollbackCauseUnfinishedUpdate:
		if e.RecordPath != "" {
			return fmt.Sprintf("an update to %s did not finish here and its failed-release record at %s could not be written; it is not installed again here. A later release is installed as usual", e.Version, e.RecordPath)
		}
		if !e.At.IsZero() {
			return fmt.Sprintf("an update to %s did not finish here on %s; it is not installed again here. A later release is installed as usual", e.Version, e.At.UTC().Format("2006-01-02"))
		}
		return fmt.Sprintf("an update to %s did not finish here; it is not installed again here. A later release is installed as usual", e.Version)
	case rollbackCauseUnrecordedFailure:
		if e.RecordPath != "" {
			return fmt.Sprintf("%s is no longer installed here after an unsettled update and its failed-release record at %s could not be written; it is not installed again here. A later release is installed as usual", e.Version, e.RecordPath)
		}
		if !e.At.IsZero() {
			return fmt.Sprintf("%s is no longer installed here after an unsettled update recorded on %s; it is not installed again here. A later release is installed as usual", e.Version, e.At.UTC().Format("2006-01-02"))
		}
		return fmt.Sprintf("%s is no longer installed here after an unsettled update; it is not installed again here. A later release is installed as usual", e.Version)
	default:
		if e.RecordPath != "" {
			return fmt.Sprintf("%s did not finish a boot on this machine and its failed-release record at %s could not be written; it is not installed again here. A later release is installed as usual", e.Version, e.RecordPath)
		}
		if e.At.IsZero() {
			return fmt.Sprintf("%s did not finish a boot on this machine and was rolled back; it is not installed again here. A later release is installed as usual", e.Version)
		}
		return fmt.Sprintf("%s did not finish a boot on this machine on %s and was rolled back; it is not installed again here. A later release is installed as usual",
			e.Version, e.At.UTC().Format("2006-01-02"))
	}
}

func (t target) refusedHere(available string) error {
	if available == "" {
		return nil
	}
	var unreadableErr error
	if err := t.refusedInFailedFile(available); err != nil {
		var ur *FailedRecordUnreadableError
		if !errors.As(err, &ur) {
			return err
		}
		unreadableErr = err
	}
	if t.record == "" || t.hasBackupOrRefusal() {
		return unreadableErr
	}
	if _, statErr := os.Stat(t.record); errors.Is(statErr, os.ErrNotExist) {
		return unreadableErr
	}
	if t.lock != "" {
		release, lerr := lockTarget(t)
		if errors.Is(lerr, ErrAlreadyApplying) {
			return lerr
		}
		if lerr == nil {
			defer release()
		}
	}
	if err := t.refusedInRetainedRecord(available); err != nil {
		return err
	}
	return unreadableErr
}

func (t target) refusedHereLocked(available string) error {
	if available == "" {
		return nil
	}
	var unreadableErr error
	if err := t.refusedInFailedFile(available); err != nil {
		var ur *FailedRecordUnreadableError
		if !errors.As(err, &ur) {
			return err
		}
		unreadableErr = err
	}
	if err := t.refusedInRetainedRecord(available); err != nil {
		return err
	}
	return unreadableErr
}

type FailedRecordUnreadableError struct {
	Path string
	Err  error
}

func (e *FailedRecordUnreadableError) Error() string {
	return fmt.Sprintf("cannot read failed-release record %s (%v) — update eligibility is unknown, leaving the current installation untouched", e.Path, e.Err)
}

func (e *FailedRecordUnreadableError) Unwrap() error { return e.Err }

func (t target) refusedInFailedFile(available string) error {
	if t.failed == "" {
		return nil
	}
	entries, corrupt, present, readErr := t.readFailedEntries()
	if !present {
		return nil
	}
	if readErr != nil {
		if fi, serr := os.Stat(t.failed); serr == nil && fi.IsDir() {

			logsink.Warn("updates.refusal", "the failed-release path (%s) is a directory, not a record — relying on any retained update record", t.failed)
			return nil
		}
		logsink.Warn("updates.refusal", "the record of a release rolled back here (%s) could not be read (%v) — leaving it untouched and preserving the current installation", t.failed, readErr)
		return &FailedRecordUnreadableError{Path: t.failed, Err: readErr}
	}
	if corrupt {
		logsink.Warn("updates.refusal", "the record of a release rolled back here (%s) does not parse — it is removed, and updates go on as if none had failed", t.failed)
		os.Remove(t.failed)
		return nil
	}
	for _, f := range entries {
		if f.Version == available {
			return &FailedHereError{Version: f.Version, NewSHA256: f.NewSHA256, At: f.At, Cause: f.Cause}
		}
	}
	return nil
}

func (t target) refusedInRetainedRecord(available string) error {
	bars, present, err := t.retainedBarsFromRecord()
	if err != nil {
		return err
	}
	if present {
		for _, f := range bars {
			if f.Version == available {
				return &FailedHereError{Version: f.Version, NewSHA256: f.NewSHA256, At: f.At, Cause: f.Cause, RecordPath: t.failed}
			}
		}
	}
	return nil
}

func (t target) hasBackupOrRefusal() bool {
	if t.backup == "" {
		return false
	}
	_, err := os.Stat(t.backup)
	return err == nil || statRefusal(t.backup, err) != nil
}

func ownerOf(dataDir string) (string, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	return resolveLinks(abs)
}

func lockTarget(tgt target) (release func(), err error) {
	return acquireTargetLock(tgt, filelock.Lock)
}

func rlockTarget(tgt target) (release func(), err error) {
	return acquireTargetLock(tgt, filelock.RLock)
}

func acquireTargetLock(tgt target, take func(*os.File) error) (release func(), err error) {
	f, err := os.OpenFile(tgt.lock, os.O_CREATE|os.O_RDONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open the update lock: %w", err)
	}
	if err := take(f); err != nil {
		f.Close()
		if errors.Is(err, filelock.ErrHeld) {
			return nil, fmt.Errorf("%w — another process is replacing %s (%s): %w", ErrAlreadyApplying, tgt.path, tgt.lock, err)
		}
		return nil, fmt.Errorf("lock %s: %w", tgt.lock, err)
	}
	return func() { f.Close() }, nil
}

const (
	settleLockRetryCeiling  = time.Second
	settleLockRetryInterval = 25 * time.Millisecond
)

func lockTargetBounded(tgt target) (release func(), err error) {
	deadline := time.Now().Add(settleLockRetryCeiling)
	for {
		release, err = lockTarget(tgt)
		if !errors.Is(err, ErrAlreadyApplying) {
			return release, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, err
		}
		sleep := settleLockRetryInterval
		if remaining < sleep {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}

func (tgt target) replaceChecked(newHash, available string, verified *highestVerified, swap func(oldHash string) error) (already bool, err error) {
	release, err := lockTarget(tgt)
	if err != nil {
		return false, err
	}
	defer release()
	replaceStep("locked")
	have, err := imageHash(tgt.path)
	if err != nil {
		return false, fmt.Errorf("read the installed image to compare: %w", err)
	}
	if have == newHash {
		return true, nil
	}
	if available != "" {
		if err := tgt.refusedHereLocked(available); err != nil {
			return false, err
		}
		if err := tgt.belowHighest(available); err != nil {
			return false, err
		}
	}
	if verified != nil {
		if err := tgt.secondArchive(*verified); err != nil {
			return false, err
		}
	}
	if err := tgt.unclaimed(); err != nil {
		return false, err
	}
	return false, swap(have)
}

func (tgt target) unclaimed() error {
	p, present, err := readClaim(tgt.record)
	switch {
	case !present:
		return nil
	case err != nil:
		return fmt.Errorf("%w: the update record %s cannot be read (%v) — it is kept, since no identity can be shown to own it; once no update awaits a restart, remove it by hand", ErrUpdatePending, tgt.record, err)
	case tgt.hasBackupOrRefusal():
		return fmt.Errorf("%w: it was installed by the identity whose data is at %s, and that identity's next healthy boot retires it", ErrUpdatePending, p.Owner)
	default:
		return nil
	}
}

func (tgt target) claimedBy(owner string) bool {
	p, present, err := readClaim(tgt.record)
	if !present || err != nil || p.Owner != owner {
		return false
	}
	return tgt.hasBackupOrRefusal()
}
