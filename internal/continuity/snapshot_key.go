package continuity

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"io"
	"os"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (r *Runtime) snapshotKeyPath(cfg Settings) string {
	return escrow.SnapshotKeyPath(r.w.Active(cfg.Identity).KeyPath)
}

func (r *Runtime) escrowReceiptPath(cfg Settings) string {
	return escrow.ReceiptPath(r.w.Active(cfg.Identity).KeyPath)
}

func (r *Runtime) EnsureSnapshotKey(cfg Settings) {
	if r.w.Safe() {
		return
	}
	path := r.snapshotKeyPath(cfg)
	if _, err := os.Lstat(path); err == nil {
		return
	} else if !errors.Is(err, os.ErrNotExist) {
		logsink.Warn("snapshot.refusal", "the key could not be read (%v) — new snapshots cannot be taken", err)
		return
	}
	if reason, why := r.absentSnapshotKey(cfg); reason != store.UnencryptedNoKey {
		logsink.Warn("snapshot.refusal", "%s", why)
		return
	}
	key, err := escrow.NewSnapshotKey()
	if err != nil {
		logsink.Warn("snapshot.refusal", "the key could not be made (%v) — new snapshots cannot be taken", err)
		return
	}
	defer escrow.Wipe(key)
	if published, err := escrow.PublishSecret(key, path); err != nil && !published {
		logsink.Warn("snapshot.refusal", "the key could not be written (%v) — new snapshots cannot be taken", err)
		return
	}
	logsink.Info("snapshot.end", "key made %s. Snapshots are encrypted to it once an escrow holding it has been checked: Settings → Backups in the dashboard.", path)
}

func absentEntry(path string, readErr error) bool {
	if !errors.Is(readErr, os.ErrNotExist) {
		return false
	}
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

var (
	errBackupsUnlisted = errors.New("the backups folder cannot be listed")
	errSlotNotRegular  = errors.New("an entry where a snapshot belongs is not a regular file")
	errSlotUnchecked   = errors.New("an entry where a snapshot belongs could not be checked")
)

type slotFault struct {
	name string
	err  error
}

func (e *slotFault) kind() error {
	if e.err != nil {
		return errSlotUnchecked
	}
	return errSlotNotRegular
}

func (e *slotFault) Error() string {
	if e.err != nil {
		return fmt.Sprintf("%v: %s: %v", e.kind(), e.name, e.err)
	}
	return fmt.Sprintf("%v: %s", e.kind(), e.name)
}

func (e *slotFault) Is(target error) bool { return target == e.kind() }

func (e *slotFault) Unwrap() error { return e.err }

var slotInfo = func(e os.DirEntry) (os.FileInfo, error) { return e.Info() }

func encryptedSnapshotPresent(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if absentEntry(dir, err) {
			return false, nil
		}
		return false, fmt.Errorf("%w: %w", errBackupsUnlisted, err)
	}
	var uncertain error
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), escrow.SnapshotSuffix) || !backupSeqRe.MatchString(e.Name()) {
			continue
		}

		st, err := slotInfo(e)
		if err != nil {
			uncertain = &slotFault{name: e.Name(), err: err}
			continue
		}
		if st.Mode().IsRegular() {
			return true, nil
		}
		uncertain = &slotFault{name: e.Name()}
	}
	return false, uncertain
}

var receiptOpenSeam func()

var receiptReadSeam func()

const maxReceiptBytes = 64 << 10

var errReceiptNotRegular = errors.New("the escrow receipt is not a regular file")

func readEscrowReceipt(path string) ([]byte, error) {
	if receiptOpenSeam != nil {
		receiptOpenSeam()
	}
	f, err := openNoWait(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errReceiptNotRegular
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxReceiptBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxReceiptBytes {
		return nil, fmt.Errorf("the escrow receipt is larger than %d bytes, which no receipt is", maxReceiptBytes)
	}
	if receiptReadSeam != nil {
		receiptReadSeam()
	}
	return raw, nil
}

func (r *Runtime) priorSnapshotReceipt(cfg Settings) (bool, error) {
	path := r.escrowReceiptPath(cfg)
	raw, err := readEscrowReceipt(path)
	if err != nil {
		if absentEntry(path, err) {
			return false, nil
		}

		return false, err
	}
	var receipt escrow.Receipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return false, fmt.Errorf("%w: %w", errReceiptFault, err)
	}
	identity := r.w.DoorKey()
	if identity == nil {
		return false, errors.New("the identity key is not open")
	}
	if err := receipt.Verify(identity.PublicKeyBytes(), receipt.SnapshotRecipient); err != nil {
		return false, fmt.Errorf("%w: %w", errReceiptFault, err)
	}
	return true, nil
}

var errReceiptFault = errors.New("the record of the last escrow check does not read as this identity's")

type keyHistory struct {
	reason, why string
	cause       error
	entry       string
	newKeyOpen  bool
}

func (r *Runtime) keyHistoryOf(cfg Settings) keyHistory {
	const missing = "The original snapshot key is missing. Restore it from the escrow file that holds it."
	unknown := func(cause, err error) keyHistory {
		return keyHistory{reason: store.UnencryptedKeyHistoryUnknown, why: fmt.Sprintf("Snapshot key history could not be established. Check the backups and escrow receipt before a key is made: %v", err), cause: cause}
	}

	path := r.escrowReceiptPath(cfg)
	st, statErr := os.Lstat(path)
	if statErr == nil && !st.Mode().IsRegular() {
		return unknown(errReceiptNotRegular, fmt.Errorf("%w: %s", errReceiptNotRegular, path))
	}
	sealed, listErr := encryptedSnapshotPresent(r.BackupsDir(cfg))
	var checked bool
	var receiptErr error
	switch {
	case statErr == nil:
		checked, receiptErr = r.priorSnapshotReceipt(cfg)
	case !errors.Is(statErr, os.ErrNotExist):
		receiptErr = statErr
	}
	if sealed || checked {
		return keyHistory{reason: store.UnencryptedOriginalKeyMissing, why: missing, newKeyOpen: true}
	}
	if err := errors.Join(listErr, receiptErr); err != nil {
		h := unknown(nil, err)
		switch {
		case errors.Is(listErr, errBackupsUnlisted):
			h.cause = errBackupsUnlisted
		case errors.Is(listErr, errSlotUnchecked), errors.Is(listErr, errSlotNotRegular):
			var sf *slotFault
			if errors.As(listErr, &sf) {
				h.cause, h.entry = sf.kind(), sf.name
			}
		case errors.Is(receiptErr, errReceiptNotRegular):
			h.cause = errReceiptNotRegular
		case listErr == nil && errors.Is(receiptErr, errReceiptFault):
			h.cause, h.newKeyOpen = errReceiptFault, true
		}
		return h
	}
	return keyHistory{reason: store.UnencryptedNoKey, why: "this identity has no snapshot key yet; one is made at the next normal boot"}
}

func (r *Runtime) absentSnapshotKey(cfg Settings) (string, string) {
	h := r.keyHistoryOf(cfg)
	return h.reason, h.why
}

func (r *Runtime) snapshotEncryption(cfg Settings) (key []byte, recipient, reason, whyNot string) {
	key, recipient, reason, whyNot, _ = r.snapshotEncryptionChecked(cfg)
	return key, recipient, reason, whyNot
}

func (r *Runtime) snapshotEncryptionChecked(cfg Settings) (key []byte, recipient, reason, whyNot, checkedAt string) {
	key, recipient, reason, whyNot, checkedAt, _ = r.snapshotEncryptionSeen(cfg)
	return key, recipient, reason, whyNot, checkedAt
}

func (r *Runtime) snapshotEncryptionSeen(cfg Settings) (key []byte, recipient, reason, whyNot, checkedAt string, history *keyHistory) {
	path := r.snapshotKeyPath(cfg)
	key, err := os.ReadFile(path)
	if err != nil {
		if absentEntry(path, err) {
			h := r.keyHistoryOf(cfg)
			return nil, "", h.reason, h.why, "", &h
		}
		return nil, "", store.UnencryptedKeyUnusable, fmt.Sprintf("the snapshot key could not be read: %v", err), "", nil
	}
	recipient, err = escrow.SnapshotRecipient(key)
	if err != nil {
		escrow.Wipe(key)
		return nil, "", store.UnencryptedKeyUnusable, fmt.Sprintf("the snapshot key on this host is not usable: %v", err), "", nil
	}
	raw, err := readEscrowReceipt(r.escrowReceiptPath(cfg))
	if err != nil {
		escrow.Wipe(key)
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", store.UnencryptedNoEscrow, "no checked recovery copy of the snapshot key is recorded", "", nil
		}
		return nil, "", store.UnencryptedReceiptUnread, fmt.Sprintf("the escrow receipt could not be read: %v — check Settings → Backups", err), "", nil
	}
	var receipt escrow.Receipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		escrow.Wipe(key)
		return nil, "", store.UnencryptedReceiptUnread, fmt.Sprintf("the escrow receipt does not read: %v — check your escrow file again in Settings → Backups", err), "", nil
	}
	if r.w.DoorKey() == nil {
		escrow.Wipe(key)
		return nil, "", store.UnencryptedIdentityClosed, "the identity key is not open, so the escrow receipt cannot be verified", "", nil
	}
	pub := r.w.DoorKey().PublicKeyBytes()
	if err := receipt.Verify(pub, recipient); err != nil {
		escrow.Wipe(key)

		if receipt.SnapshotRecipient != recipient && receipt.Verify(pub, receipt.SnapshotRecipient) == nil {
			return nil, "", store.UnencryptedReceiptMismatch, fmt.Sprintf("%v — the snapshot key on this host is not the one whose escrow was checked. Make and check a new escrow file in Settings → Backups", err), receipt.CheckedAt, nil
		}
		return nil, "", store.UnencryptedReceiptUnread, fmt.Sprintf("the escrow receipt does not read: %v — check your escrow file again in Settings → Backups", err), "", nil
	}
	return key, recipient, "", "", receipt.CheckedAt, nil
}
