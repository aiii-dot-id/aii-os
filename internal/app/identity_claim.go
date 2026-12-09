package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/filelock"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const identityClaimName = ".identity.lock"

var errIdentityRunning = errors.New("this identity is already running in another process")

var errDatabaseSymlink = errors.New("database path must not be a symlink")

func dbClaimPathFor(dbPath string) (string, error) {
	if dbPath == "" {
		return "", fmt.Errorf("database path is empty")
	}
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return "", fmt.Errorf("resolve database path %s: %w", dbPath, err)
	}
	base := filepath.Base(abs)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) || abs == filepath.Dir(abs) {
		return "", fmt.Errorf("invalid database path %s", dbPath)
	}
	var missing []string
	cur := filepath.Dir(abs)
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspect database directory %s: %w", cur, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("inspect database directory %s: %w", cur, err)
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
	resolvedAnc, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", fmt.Errorf("resolve database directory %s: %w", cur, err)
	}
	ancInfo, err := os.Stat(resolvedAnc)
	if err != nil {
		return "", fmt.Errorf("inspect database directory %s: %w", resolvedAnc, err)
	}
	if !ancInfo.IsDir() {
		return "", fmt.Errorf("database directory %s is not a directory", resolvedAnc)
	}
	parts := make([]string, 0, len(missing)+2)
	parts = append(parts, resolvedAnc)
	for i := len(missing) - 1; i >= 0; i-- {
		parts = append(parts, missing[i])
	}
	parts = append(parts, base)
	resolved := filepath.Join(parts...)
	if err := checkDatabaseTargetNotSymlink(resolved, dbPath); err != nil {
		return "", err
	}
	return resolved, nil
}

func checkDatabaseTargetNotSymlink(resolved, configured string) error {
	fi, err := os.Lstat(resolved)
	if err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", errDatabaseSymlink, configured)
		}
		if fi.IsDir() {
			return fmt.Errorf("database path %s is a directory", configured)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect database path %s: %w", configured, err)
	}
	return nil
}

func (a *App) claimIdentity(dir string) (release func(), err error) {
	if a.identityClaim != nil {
		if a.identityClaimDir != "" {
			absDir, err := filepath.Abs(dir)
			if err != nil {
				return nil, fmt.Errorf("resolve the identity's data directory %s: %w", dir, err)
			}
			realDir, err := filepath.EvalSymlinks(absDir)
			if err != nil {
				return nil, fmt.Errorf("resolve the identity's data directory %s: %w", dir, err)
			}
			if realDir != a.identityClaimDir {
				return nil, fmt.Errorf("identity data directory %s changed after startup lock was taken (claimed %s, now resolves to %s)", dir, a.identityClaimDir, realDir)
			}
		}
		return func() {}, nil
	}
	if err := fileperm.MkdirOwnerOnlyIfAbsent(dir); err != nil {
		return nil, fmt.Errorf("the identity's data directory %s: %w", dir, err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve the identity's data directory %s: %w", dir, err)
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return nil, fmt.Errorf("resolve the identity's data directory %s: %w", dir, err)
	}
	f, err := os.OpenFile(filepath.Join(realDir, identityClaimName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the identity's claim in %s: %w", dir, err)
	}
	if err := filelock.Lock(f); err != nil {
		f.Close()
		if errors.Is(err, filelock.ErrHeld) {
			return nil, fmt.Errorf("%w: the identity whose data is in %s — this start changed nothing; stop that process, or start a different identity", errIdentityRunning, dir)
		}
		return nil, fmt.Errorf("cannot take the identity's claim in %s: %w", dir, err)
	}
	a.identityClaim = f
	a.identityClaimDir = realDir
	return a.releaseIdentityClaim, nil
}

func (a *App) claimStartup(ledgerDir, dbPath string) (release func(), err error) {
	tookID := a.identityClaim == nil
	relID, err := a.claimIdentity(ledgerDir)
	if err != nil {
		return nil, err
	}
	tookDB := a.dbClaim == nil
	relDB, err := a.claimDatabase(ledgerDir, dbPath)
	if err != nil {
		if tookID {
			relID()
		}
		return nil, err
	}
	a.closeDataDirToOthers(ledgerDir)
	startupClaimStep("afterClaim")
	return func() {
		if tookDB {
			relDB()
		}
		if tookID {
			relID()
		}
	}, nil
}

func (a *App) claimDatabase(ledgerDir, dbPath string) (release func(), err error) {
	if a.dbClaim != nil {

		if resolved, err := dbClaimPathFor(dbPath); err != nil {
			return nil, err
		} else if a.dbClaimPath != "" && resolved != a.dbClaimPath {
			return nil, fmt.Errorf("database path %s changed after startup lock was taken (claimed %s, now resolves to %s)", dbPath, a.dbClaimPath, resolved)
		}
		return func() {}, nil
	}
	resolved, err := dbClaimPathFor(dbPath)
	if err != nil {
		return nil, err
	}
	lockPath := resolved + ".lock"
	if ledgerDir != "" {
		if absDir, aerr := filepath.Abs(ledgerDir); aerr == nil {
			if realDir, rerr := filepath.EvalSymlinks(absDir); rerr == nil {
				if lockPath == filepath.Join(realDir, identityClaimName) {
					return nil, fmt.Errorf("database lock path %s collides with %s", lockPath, identityClaimName)
				}
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o700); err != nil {
		return nil, fmt.Errorf("the identity's database directory %s: %w", filepath.Dir(resolved), err)
	}
	if fi, serr := os.Lstat(lockPath); serr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: lock file %s", errDatabaseSymlink, lockPath)
	} else if serr != nil && !errors.Is(serr, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect database claim %s: %w", lockPath, serr)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the database claim %s: %w", lockPath, err)
	}
	if err := filelock.Lock(f); err != nil {
		f.Close()
		if errors.Is(err, filelock.ErrHeld) {
			return nil, fmt.Errorf("%w: the database %s is already open in another process — this start changed nothing; stop that process, or configure a different database path", errIdentityRunning, resolved)
		}
		return nil, fmt.Errorf("cannot take the database claim %s: %w", lockPath, err)
	}
	if fi, serr := os.Lstat(lockPath); serr != nil {
		f.Close()
		return nil, fmt.Errorf("verify database claim %s: %w", lockPath, serr)
	} else if fi.Mode()&os.ModeSymlink != 0 {
		f.Close()
		return nil, fmt.Errorf("%w: lock file %s", errDatabaseSymlink, lockPath)
	} else if st, ferr := f.Stat(); ferr != nil {
		f.Close()
		return nil, fmt.Errorf("stat database claim %s: %w", lockPath, ferr)
	} else if !os.SameFile(fi, st) {
		f.Close()
		return nil, fmt.Errorf("database claim %s changed while acquiring lock", lockPath)
	}
	if err := checkDatabaseTargetNotSymlink(resolved, dbPath); err != nil {
		f.Close()
		return nil, err
	}
	a.dbClaim = f
	a.dbClaimPath = resolved
	return a.releaseDatabaseClaim, nil
}

func (a *App) claimedDBPath(cfg Config) string {
	if a.dbClaimPath != "" {
		return a.dbClaimPath
	}
	return cfg.Identity.DBPath
}

func (a *App) claimedLedgerPath(cfg Config) string {
	if a.identityClaimDir != "" && cfg.Identity.LedgerPath != "" {
		return filepath.Join(a.identityClaimDir, filepath.Base(cfg.Identity.LedgerPath))
	}
	return cfg.Identity.LedgerPath
}

func (a *App) claimedKeyPath(cfg Config) string {
	if a.identityClaimDir != "" && cfg.Identity.KeyPath != "" && cfg.Identity.LedgerPath != "" {
		keyDir, kerr := filepath.Abs(filepath.Dir(cfg.Identity.KeyPath))
		ledgerDir, lerr := filepath.Abs(filepath.Dir(cfg.Identity.LedgerPath))
		if kerr == nil && lerr == nil && keyDir == ledgerDir {
			return filepath.Join(a.identityClaimDir, filepath.Base(cfg.Identity.KeyPath))
		}
	}
	return cfg.Identity.KeyPath
}

func (a *App) claimedIdentityConfig(cfg Config) Config {
	cfg.Identity.KeyPath = a.claimedKeyPath(cfg)
	cfg.Identity.LedgerPath = a.claimedLedgerPath(cfg)
	cfg.Identity.DBPath = a.claimedDBPath(cfg)
	return cfg
}

func (a *App) claimedContinuitySettings(cfg Config) continuity.Settings {
	return continuitySettingsOf(a.claimedIdentityConfig(cfg))
}

func (a *App) releaseDatabaseClaim() {
	if a.dbClaim == nil {
		return
	}
	a.dbClaim.Close()
	a.dbClaim = nil
	a.dbClaimPath = ""
}

func (a *App) releaseIdentityClaim() {
	a.releaseDatabaseClaim()
	if a.identityClaim == nil {
		return
	}
	a.identityClaim.Close()
	a.identityClaim = nil
	a.identityClaimDir = ""
}

var closeDataDir = fileperm.CloseOwnerOnlyDir

const junctionedDataDirSentence = "The identity's data folder %[1]s was not checked or closed to other accounts by this start: the record folder %[2]s is the same folder under another name, through a junction, and the start closes the data folder only when the record is named by that folder's own path. To fix it, change %[3]s in the configuration to name the same files by the folder's own path, %[1]s, then start the identity again."

func junctionedSettingsNamed(ledger, db bool) string {
	switch {
	case ledger && db:
		return "ledger_path and db_path"
	case ledger:
		return "ledger_path"
	}
	return ""
}

func oneFolderUnderTwoNames(name, other string, existing func(string) (string, error)) bool {
	if name == other {
		return false
	}
	via, err := existing(name)
	viaOther, oerr := existing(other)
	return err == nil && oerr == nil && via == viaOther
}

const redirectedGuardSentence = "No backup can be written for this identity, because %s"

func (a *App) closeDataDirToOthers(ledgerDir string) {
	a.closeDataDirToOthersWith(ledgerDir, resolvedDir, firewall.ResolveExisting)
}

func (a *App) closeDataDirToOthersWith(ledgerDir string, kept, existing func(string) (string, error)) {
	a.cfgMu.RLock()
	loaded := a.cfg != nil
	a.cfgMu.RUnlock()
	if !loaded {
		return
	}
	cfg := a.configSnapshot()
	source := cfg.SourcePath
	if source == "" {
		return
	}
	standard := filepath.Join(identityHomeFromConfig(source), "data")
	realStandard, err := kept(standard)
	if err != nil {
		return
	}
	realLedger, err := kept(ledgerDir)
	if err != nil || realLedger != realStandard || a.identityClaimDir != realLedger {

		if err == nil && oneFolderUnderTwoNames(realLedger, realStandard, existing) {

			db := false
			if cfg.Identity.DBPath == "" {

			} else if realDB, derr := kept(filepath.Dir(cfg.Identity.DBPath)); derr == nil {
				db = oneFolderUnderTwoNames(realDB, realStandard, existing)
			}
			logsink.Warn("snapshot.decision", junctionedDataDirSentence, standard, ledgerDir, junctionedSettingsNamed(true, db))
		}
		return
	}
	changed, cerr := closeDataDir(standard)

	retained := 0
	if cerr == nil {
		retained = closeRetainedBackups(standard)
	}

	ok, why, gerr := dataDirAccepted(standard)

	redirected := errors.Is(gerr, continuity.ErrDataDirRedirected)
	if redirected {
		ok, why, gerr = false, continuity.RedirectedReason(gerr), nil
	}

	closeFailed := cerr != nil && !errors.Is(cerr, fileperm.ErrOwnedByAnother)

	foundAfterClose := changed && cerr != nil

	movedBefore := !changed && errors.Is(cerr, fileperm.ErrRootMoved)

	notAskedBefore := !changed && !movedBefore && errors.Is(cerr, fileperm.ErrNameNotAsked)

	heldNotReadBefore := !changed && !movedBefore && !notAskedBefore && heldNotReadPart(cerr) != nil

	trusteeNotReadBefore := !changed && !movedBefore && !notAskedBefore && !heldNotReadBefore && processTrusteeNotReadPart(cerr) != nil
	switch {
	case trusteeNotReadBefore:

		said := trusteeNotReadBeforeSentence
		if gerr == nil && ok {
			said += rootMovedBackupsSentence
		}
		logsink.Warn("snapshot.refusal", said, standard)

		switch {
		case gerr != nil && processTrusteeNotReadPart(gerr) != nil:
			logsink.Warn("snapshot.refusal", guardTrusteeNotReadSentence, standard)
			logsink.Warn("snapshot.error", guardTrusteeNotReadDetail, standard, gerr)
		case gerr != nil:
			logsink.Warn("snapshot.refusal", guardNotCheckedSentence, standard, gerr)
		case !ok:
			logsink.Warn("snapshot.refusal", guardRefusedSentence, standard, why)
		}
	case foundAfterClose || movedBefore || notAskedBefore || heldNotReadBefore:

		category := "snapshot.decision"
		if movedBefore || notAskedBefore || heldNotReadBefore {
			category = "snapshot.refusal"
		}
		said, args := closeFindingSaid(standard, changed, cerr, gerr == nil && ok)
		logsink.Warn(category, said, args...)

		back := closePartsOf(cerr).back
		if !changed || back == nil || processTrusteeNotReadPart(back) == nil {
			back = nil
		}
		if back != nil {
			logsink.Warn("snapshot.error", backTrusteeNotReadDetail, standard, back)
		}

		switch {
		case gerr != nil && back != nil && processTrusteeNotReadPart(gerr) != nil:
			logsink.Warn("snapshot.refusal", guardTrusteeNotReadSentence, standard)
			logsink.Warn("snapshot.error", guardTrusteeNotReadDetail, standard, gerr)
		case gerr != nil && processTrusteeNotReadPart(gerr) != nil:
			logsink.Warn("snapshot.refusal", guardTrusteeNotReadAloneSentence, standard)
			logsink.Warn("snapshot.error", guardTrusteeNotReadDetail, standard, gerr)
		case gerr != nil:
			logsink.Warn("snapshot.refusal", guardNotCheckedSentence, standard, gerr)
		case !ok:
			logsink.Warn("snapshot.refusal", guardRefusedSentence, standard, why)
		}
	case redirected:

		logsink.Warn("snapshot.refusal", redirectedGuardSentence, why)
	case errors.Is(cerr, fileperm.ErrEntryUnexamined):

		logsink.Warn("snapshot.refusal", entryUnexaminedSentence, standard, entryOf(cerr, fileperm.ErrEntryUnexamined))
	case errors.Is(cerr, fileperm.ErrEntryOfAnother):

		logsink.Warn("snapshot.refusal", entryOfAnotherSentence, standard, entryOf(cerr, fileperm.ErrEntryOfAnother))
	case errors.Is(cerr, fileperm.ErrChangedDuringClose):

		logsink.Warn("snapshot.refusal", "The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is. The close stopped because the data folder or something inside it changed: %v. The close changed no permissions. No backup is written into it until it is found closed. Starting the identity again tries the close again.", standard, cerr)
	case errors.Is(cerr, fileperm.ErrUnverifiedJunction):

		logsink.Warn("snapshot.refusal", "The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because a junction in it could not be followed: %v. No backup is written into it until it is found closed. To fix it, put back the folder that junction leads to, or remove that one junction, then start the identity again.", standard, cerr)
	case errors.Is(cerr, fileperm.ErrSharedFile) || errors.Is(cerr, fileperm.ErrLinkOrJunction):

		logsink.Warn("snapshot.refusal", "The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because closing it would also change a file that has another name, or reach through a link or a junction: %v. No backup is written into it until it is found closed. To fix it, remove that second name, link or junction from the folder, then start the identity again.", standard, cerr)
	case closeFailed:
		logsink.Warn("snapshot.refusal", "The identity's data folder %s was not found closed to other accounts as this version requires, and could not be closed: %v. No backup is written into it until it is found closed. To fix it, make this account the folder's owner and allow it to change the folder's permissions, then start the identity again.", standard, cerr)
	case gerr != nil && processTrusteeNotReadPart(gerr) != nil:
		logsink.Warn("snapshot.refusal", guardTrusteeNotReadAloneSentence, standard)
		logsink.Warn("snapshot.error", guardTrusteeNotReadDetail, standard, gerr)
	case gerr != nil:
		logsink.Warn("snapshot.refusal", guardNotCheckedSentence, standard, gerr)
	case !ok:
		logsink.Warn("snapshot.refusal", guardRefusedSentence, standard, why)
	case changed:
		logsink.Info("snapshot.decision", closedSentenceHere(), standard)
	}
	if retained > 0 {
		logsink.Info("snapshot.decision", retainedBackupsClosedSentence, filepath.Join(standard, continuity.BackupsDirName), retained, backupsNoun(retained))
	}
}

func entryOf(err, class error) string {
	var pe *os.PathError
	if errors.As(err, &pe) && errors.Is(pe.Err, class) {
		return pe.Path
	}
	return fmt.Sprintf("an entry (%v)", err)
}

const (
	entryOfAnotherSentence  = "The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because it holds %s, which belongs to another account, and closing the folder would not take that account's control of it away. No backup is written into it until it is found closed. To fix it, remove that entry or move it out of the data folder, then start the identity again."
	entryUnexaminedSentence = "The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because it holds %s, which this account is not allowed to examine, so whose it is could not be read. No backup is written into it until it is found closed. To fix it, remove that entry or move it out of the data folder, then start the identity again."
)

const foundAfterCloseSentence = "The identity's data folder %[1]s had its permissions changed to close it to other accounts. The check made afterwards found this: %[2]v. What it names came while the folder was being closed, and the change may have reached it, so look at it. Nothing more is done about it on later starts."

func foundNamesAnEntry(err error) bool {
	return errors.Is(err, fileperm.ErrLinkOrJunction) || errors.Is(err, fileperm.ErrSharedFile) ||
		errors.Is(err, fileperm.ErrEntryOfAnother) || errors.Is(err, fileperm.ErrEntryUnexamined)
}

const readBackFailedSentence = "The identity's data folder %[1]s had its permissions changed to close it to other accounts. Reading it back afterwards failed with this error: %[2]v. Whether the folder is now closed to them is not known."

const (
	rootMovedSentence        = "The folder that was at %[1]s had its permissions changed to close it to other accounts, but %[1]s no longer leads to that folder: %[2]v. The close did not examine what is at %[1]s now, so whether that is closed to other accounts is not known from it."
	rootMovedBackupsSentence = " The backup guard examined what is at %[1]s now and accepts it, so backups are written into it."
)

const backupsAgainSentence = " The backup guard accepts the folder, so backups are written into it again."

const closedSentence = "The identity's data folder %s was open to other accounts, as an older version made it. Its own permissions now admit only this account, and what takes its permissions from the folder follows; an entry inside that has permissions of its own keeps them. With that, backups can be written into it again."

const (
	guardTrusteeNotReadSentence = "Whether the identity's data folder %s may hold a backup could not be checked, for the same reason. No backup is written into it until it can be."

	guardTrusteeNotReadDetail = "The backup guard's check of %s could not read which accounts AII OS admits to its own folders: %v"
	backTrusteeNotReadDetail  = "Checking the permissions written on %s could not read which accounts AII OS admits to its own folders: %v"
	guardNotCheckedSentence   = "Whether the identity's data folder %s may hold a backup could not be checked: %v. No backup is written into it until it can be. Make sure this account can read the folder and its permissions, then start the identity again."
	guardRefusedSentence      = "The identity's data folder %s cannot hold a backup: %s. No backup is written into it until that is fixed. To fix it, make the folder and its backups folder ordinary folders owned by this account, with the backups folder inside the data folder and not the data folder itself, and with no permissions that let other accounts in; then start the identity again."

	guardTrusteeNotReadAloneSentence = "Whether the identity's data folder %s may hold a backup could not be checked, because AII OS could not read which accounts it admits to its own folders (this account, SYSTEM and Administrators). No backup is written into it until it can be."
)

const retainedBackupsClosedSentence = "In the identity's backups folder %s, the start closed %d retained %s that other accounts could read; what they hold is unchanged."

func backupsNoun(n int) string {
	if n == 1 {
		return "backup"
	}
	return "backups"
}

var (
	closeRetained     = fileperm.CloseRetainedToOthers
	retainedClosedNow = fileperm.RetainedClosedToOthers
	holdRetainedRoots = fileperm.HoldRetainedRoots
)

func closeRetainedBackups(data string) int {
	backups := filepath.Join(data, continuity.BackupsDirName)
	for _, dir := range []string{data, backups} {
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() {
			return 0
		}
	}
	release, err := holdRetainedRoots(data, backups)
	if err != nil {
		return 0
	}
	defer release()
	entries, err := os.ReadDir(backups)
	if err != nil {
		return 0
	}
	closed := 0
	for _, e := range entries {
		entry := filepath.Join(backups, e.Name())
		changed, err := closeRetained(entry)
		if err != nil || !changed {
			continue
		}
		if ok, err := retainedClosedNow(entry); err == nil && ok {
			closed++
		}
	}
	return closed
}

var dataDirAccepted = continuity.DataDirAcceptedForBackups

func resolvedDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
