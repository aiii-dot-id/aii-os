package continuity

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

var publishSnapshotKey = escrow.PublishSecret

func (r *Runtime) startNewSnapshotKey() (string, error) {
	if r.waiting() {
		return "", errors.New("This start is DEGRADED, waiting for Ring 5. A new snapshot key is started from a start that has completed.")
	}
	if r.w.Safe() {
		return "", errors.New("This start is SAFE. A new snapshot key is started from a normal start.")
	}
	if r.w.DoorKey() == nil {
		return "", errors.New("The identity's key is not open in this start.")
	}
	if !r.maint.mu.TryLock() {
		return "", errors.New("A maintenance pass is running right now. Start the new key when it is done.")
	}
	defer r.maint.mu.Unlock()
	cfg := r.w.Settings()
	path := r.snapshotKeyPath(cfg)
	if _, err := os.Lstat(path); err == nil {
		return "", errors.New("This machine has a snapshot key, so there is no new one to start. Nothing was written.")
	} else if !absentEntry(path, err) {
		logsink.Warn("snapshot.refusal", "a new snapshot key was asked for, and its place could not be read: %v", err)
		return "", errors.New("This machine could not tell whether a snapshot key is here, so nothing was written. The host log says why.")
	}
	if !r.newKeyOpen(cfg) {
		return "", errors.New("A new snapshot key is started only where the original is missing, or where the record of the last escrow check does not read as this identity's. Nothing was written.")
	}
	key, err := escrow.NewSnapshotKey()
	if err != nil {
		logsink.Warn("snapshot.refusal", "a new snapshot key could not be made: %v", err)
		return "", errors.New("A new snapshot key could not be made, so nothing was written. The host log says why.")
	}
	defer escrow.Wipe(key)
	published, err := publishSnapshotKey(key, path)
	if !published {
		logsink.Warn("snapshot.refusal", "a new snapshot key could not be written: %v", err)
		return "", errors.New("The new snapshot key could not be written, and nothing else was changed. The host log says why.")
	}
	logsink.Warn("snapshot.decision", "the person started a new snapshot key in place of the original, which is missing; snapshots made with the original key open only with that key")
	said := "A new snapshot key is in place. Make an escrow file below and check it; no snapshot is taken until then. Snapshots made with the original key open only with that key."
	if err != nil {
		logsink.Warn("snapshot.refusal", "the new snapshot key is written, and its durability is not proven: %v", err)
		said += " The key is written, and this machine could not confirm it is safely on its disk; the host log says why. Pressing again leaves this key as it is."
	}
	return said, nil
}

func (r *Runtime) putBackMissingSnapshotKey(cfg Settings, snapKey []byte, recipient string) (string, error) {

	if !r.maint.mu.TryLock() {
		return "", errors.New("A maintenance pass is running right now. Check the escrow file again when it is done.")
	}
	defer r.maint.mu.Unlock()
	if reason, _ := r.absentSnapshotKey(cfg); reason != store.UnencryptedOriginalKeyMissing {
		return "", nil
	}
	faulty := errors.New("The record of the last escrow check on this machine does not read as this identity's, so no key is put back against it, and nothing was written. Start a new snapshot key below; snapshots made with the original key open only with that key. Keep any escrow file of the original key: it is what opens them.")
	receiptPath := r.escrowReceiptPath(cfg)
	var said string
	raw, err := readEscrowReceipt(receiptPath)
	switch {
	case err == nil:
		var receipt escrow.Receipt
		if json.Unmarshal(raw, &receipt) != nil || receipt.Verify(r.w.DoorKey().PublicKeyBytes(), receipt.SnapshotRecipient) != nil {
			return "", faulty
		}
		if receipt.SnapshotRecipient != recipient {
			return "", errors.New("That escrow file holds a different snapshot key from the one this machine last had checked. Nothing was written.")
		}
		said = "That escrow file holds the snapshot key this machine last had checked. It is put back, and the escrow is checked."
	case absentEntry(receiptPath, err):
		dir := r.BackupsDir(cfg)
		newest := ""
		kept, _ := keptSnapshots(dir)
		for i := len(kept) - 1; i >= 0; i-- {
			if kept[i].Encrypted {
				newest = kept[i].Name
				break
			}
		}
		if newest == "" || escrow.SnapshotKeyOpens(filepath.Join(dir, newest), snapKey) != nil {
			return "", errors.New("The snapshot key in that escrow file does not open the newest snapshot kept here. Nothing was written.")
		}
		said = "The snapshot key in that escrow file opens the newest snapshot kept here, " + newest + ". It is put in place, and the escrow is checked."
	default:
		logsink.Warn("escrow.error", "a missing snapshot key was not put back: the escrow receipt could not be read: %v", err)
		return "", faulty
	}
	published, err := publishSnapshotKey(snapKey, r.snapshotKeyPath(cfg))
	if !published {
		logsink.Error("escrow.error", "the missing snapshot key could not be put back: %v", err)
		return "", errors.New("The snapshot key could not be put back, and nothing was written. The host log says why.")
	}
	logsink.Warn("escrow.decision", "the missing snapshot key was put back from an escrow file checked on the Backups page")
	if err != nil {
		logsink.Warn("escrow.error", "the snapshot key put back is written, and its durability is not proven: %v", err)
		said += " The key is written, and this machine could not confirm it is safely on its disk; the host log says why."
	}
	return said, nil
}

func historyUnknownForPerson(h keyHistory) string {
	switch {
	case errors.Is(h.cause, errBackupsUnlisted):
		return "The backups folder cannot be listed, so the snapshot key's history cannot be established. No key is made until it can be."
	case errors.Is(h.cause, errSlotUnchecked):
		return "An entry where a snapshot belongs, " + h.entry + ", could not be checked, so the snapshot key's history cannot be established. No key is made until it can be."
	case errors.Is(h.cause, errSlotNotRegular):
		return "An entry where a snapshot belongs, " + h.entry + ", is not a file, so the snapshot key's history cannot be established. No key is made until it is put right."
	case errors.Is(h.cause, errReceiptNotRegular):
		return "The place of the escrow receipt holds something that is not a file, so the snapshot key's history cannot be established. No key is made until it is put right. The host log names it."
	case errors.Is(h.cause, errReceiptFault):
		return "The record of the last escrow check on this machine does not read as this identity's, so the snapshot key's history cannot be established. Start a new snapshot key below; snapshots made with the original key open only with that key. Keep any escrow file of the original key: it is what opens them."
	}
	return unencryptedForPerson(store.UnencryptedKeyHistoryUnknown)
}

func (r *Runtime) newKeyOpen(cfg Settings) bool { return r.keyHistoryOf(cfg).newKeyOpen }
