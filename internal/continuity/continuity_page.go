package continuity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/cognitive"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (r *Runtime) WireHooks(h *dashboard.WSHandler) {
	h.Continuity = r.continuityHooks()
}

func (r *Runtime) continuityHooks() *dashboard.ContinuityHooks {
	return &dashboard.ContinuityHooks{

		Background: r.w.Go,
		View:       r.continuityView,
		Take: func(ctx context.Context) (dashboard.ContinuityView, error) {
			ctx, done := r.w.UntilStopped(ctx)
			defer done()
			return r.personTake(ctx)
		},
		Verify: func(ctx context.Context, name string) (string, error) {
			ctx, done := r.w.UntilStopped(ctx)
			defer done()
			return r.personVerify(ctx, name)
		},
		EscrowCreate:  r.escrowCreateHere,
		EscrowCheck:   r.escrowCheckHere,
		EscrowPutBack: r.escrowPutBackHere,
		RestorePlan: func(source, name string) (dashboard.RestorePlan, error) {
			p, err := r.restorePlan(source, name)
			return dashboard.RestorePlan{Source: p.Source, Name: p.Name, At: p.At, Encrypted: p.Encrypted, RestoredTo: p.RestoredTo,
				LiveThrough: p.LiveThrough, NoLiveRecord: p.NoLiveRecord, SetAside: p.SetAside, Witnessed: p.Witnessed, WitnessedSetAside: p.WitnessedSetAside,
				WitnessHash: p.WitnessHash, WitnessURL: p.WitnessURL, Identity: p.Identity, ConfirmText: p.ConfirmText, AsideUnder: p.AsideUnder}, err
		},
		Restore:         r.requestRestore,
		KeyBack:         r.putBackKey,
		SnapshotKeyBack: r.putBackSnapshotKey,
		SnapshotKeyNew:  r.startNewSnapshotKey,
		Download:        r.downloadSnapshot,
	}
}

func (r *Runtime) downloadSnapshot(name string) (io.ReadCloser, int64, error) {
	cfg := r.w.Settings()
	dir := r.BackupsDir(cfg)
	kept, _ := keptSnapshots(dir)
	for _, k := range kept {
		if k.Name != name {
			continue
		}
		if !k.Encrypted {
			return nil, 0, errors.New("That snapshot is not encrypted, so it is not offered for download: it holds every conversation in the clear. Make or check an escrow file under Keys, and the next snapshot is encrypted; Back up now makes one at once.")
		}
		f, err := atomicfile.Open(filepath.Join(dir, k.Name))
		if err != nil {
			return nil, 0, fmt.Errorf("That snapshot could not be opened: %s.", fsWhy(err))
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, fmt.Errorf("That snapshot could not be read: %s.", fsWhy(err))
		}
		logsink.Info("snapshot.end", "%s handed to the operator's browser to keep off this machine (%d bytes)", k.Name, st.Size())
		return f, st.Size(), nil
	}
	return nil, 0, errors.New("That snapshot is not in the list any more. Reload the list.")
}

func (r *Runtime) continuityView() dashboard.ContinuityView {
	cfg := r.w.Settings()
	now := time.Now()
	v := dashboard.ContinuityView{
		Enabled:    MaintenanceEnabled(cfg.Maintenance),
		BackupKeep: MaintenanceKeep(cfg.Maintenance),
		Chain:      r.w.BootChain(),
	}
	v.Safe = r.w.Safe()
	v.Waiting = r.waiting()
	v.KeyAbsent = v.Safe && r.keyAbsent(cfg)
	v.RecordAbsent = v.KeyAbsent && r.recordAbsent(cfg)
	v.KeyUnnamed = v.Safe && !v.KeyAbsent && r.keyUnnamed(cfg)
	if v.Safe && !v.KeyAbsent && r.w.Key() != nil {
		v.SnapshotKeyMismatch, v.SnapshotKeyAbsent = r.snapshotKeyMismatch(cfg)
	}
	if v.Enabled && !v.Safe {
		v.NextPass = time.UnixMilli(cognitive.NextLocalDaily(now, maintenanceHourLocal, 0)).UTC().Format(time.RFC3339)
	}
	kept, _ := keptSnapshots(r.BackupsDir(cfg))
	for i := len(kept) - 1; i >= 0; i-- {
		k := kept[i]
		v.Snapshots = append(v.Snapshots, dashboard.ContinuitySnapshot{
			Name: k.Name, At: k.at().UTC().Format(time.RFC3339), Record: k.Record, OnDemand: k.OnDemand, Encrypted: k.Encrypted,
		})
	}
	if r.w.Store() != nil {
		if st, ok, err := r.w.Store().ContinuityStatus(); err == nil && ok {

			v.LastPass = &dashboard.ContinuityPass{At: st.At, Outcome: st.Outcome, Detail: st.Detail, Snapshot: st.Snapshot, FailingSince: st.FailingSince}
		}
	}

	key, _, reason, _, checkedAt, h := r.snapshotEncryptionSeen(cfg)
	escrow.Wipe(key)
	v.Encrypting = reason == ""
	v.Unencrypted = reason
	v.UnencryptedText = unencryptedForPerson(reason)
	if h != nil {
		if h.reason == store.UnencryptedKeyHistoryUnknown {
			v.UnencryptedText = historyUnknownForPerson(*h)
		}
		v.NewKeyOpen = !r.w.Safe() && h.newKeyOpen
	}

	v.EscrowCheckedAt = checkedAt
	if checkedAt == "" && reason != "" && reason != store.UnencryptedNoEscrow && reason != store.UnencryptedNoKey {
		v.EscrowStatus = escrowStateFor(reason)
	}
	v.EscrowCovers = reason == ""
	v.Successor = r.successorView(cfg)
	for _, set := range setAsideSets(cfg) {
		v.SetAside = append(v.SetAside, dashboard.ContinuitySetAside{Name: set.Name, Path: set.Path, Bytes: set.Bytes,
			SetAsideAt: set.Record.SetAsideAt, WasThrough: set.Record.WasThrough, RestoredFrom: set.Record.RestoredFrom, RestoredTo: set.Record.RestoredTo, PutBackAt: set.Record.PutBackAt})
	}
	if f := lastRestoreFailure(cfg); f != nil {
		v.RestoreFailed = "A restore from " + f.Request.Name + " was asked for and NOT performed: " + f.Why + "."
	}
	if r.w.Store() != nil {
		if last, ok, err := r.w.Store().LastRestore(); err == nil && ok {
			v.Restored = restoredForPerson(last)
		}
	}
	return v
}

func restoredForPerson(r store.Restore) string {
	from := RestoredFrom(r)
	said := "Last " + from + ", on " + r.At.UTC().Format("2006-01-02 15:04 MST") + ". "
	if r.Unsigned {
		said += "That snapshot carried no signature of the identity's key (snapshots made before AII OS 0.2.0 carry none). No record of the identity was on this machine, so it was restored as it proved, and nothing held its database to the identity. "
	}
	return said + "Messages to people that were still waiting to be sent in it were not sent again, because they may already have been sent before the restore: each is marked so, and the identity was told. " +
		"An alarm that was due before the restore fires after it, marked the same way."
}

func unencryptedForPerson(reason string) string {
	switch reason {
	case "":
		return ""
	case store.UnencryptedOriginalKeyMissing:
		return "The original snapshot key is missing. If you have the escrow file that holds it, check that file below and the key is put back. Otherwise start a new key below. Snapshots made with the original key open only with that key. Keep any escrow file of the original key: it is what opens them."
	case store.UnencryptedKeyHistoryUnknown:
		return "The snapshot key history could not be established. Check the backups and escrow receipt before making a key."
	case store.UnencryptedNoKey:
		return "This identity has no snapshot key yet. One is made at the next normal start."
	case store.UnencryptedKeyUnusable:
		return "The snapshot key on this machine does not read as a key. New snapshots wait until it is replaced."
	case store.UnencryptedNoEscrow:
		return "No new snapshot can be made yet. Make an escrow file below and check that it holds the snapshot key."
	case store.UnencryptedReceiptUnread:
		return "The record of the last escrow check does not read. Check your escrow file again below."
	case store.UnencryptedReceiptMismatch:
		return "The snapshot key on this machine is not the one your checked escrow holds. Make a new escrow file below and check it."
	case store.UnencryptedIdentityClosed:
		return "The identity's key is not open in this start, so the escrow check cannot be confirmed."
	}
	return "The reason was not recorded."
}

func (r *Runtime) personTake(ctx context.Context) (dashboard.ContinuityView, error) {
	if _, err := r.takeOnDemand(ctx, false, time.Now()); err != nil {
		return r.continuityView(), personError(err)
	}
	return r.continuityView(), nil
}

func (r *Runtime) personVerify(ctx context.Context, name string) (string, error) {
	out, err := r.verifyKept(ctx, name, false, time.Now())
	return out, personError(err)
}

func personError(err error) error {
	var r *Refusal
	if !errors.As(err, &r) {
		return err
	}
	switch r.Reason {
	case "waiting":
		return errors.New("This start is DEGRADED: it is waiting for Ring 5, asks for it again by itself, and makes no files until it completes. Try again once it has.")
	case "safe":
		return errors.New("This start is SAFE: it verifies and reports and makes no files. Restart normally first.")
	case "disabled":
		return errors.New("The maintenance pass is switched off. Switch it on above first.")
	case "busy":
		return errors.New("A maintenance pass is running right now. Try again when it is done.")
	case "none":
		return errors.New("There is no snapshot yet. Press Back up now to make the first.")
	case "unknown":
		return errors.New("That snapshot is not in the list any more. Reload the list.")
	case "unsigned":
		return errors.New("That snapshot carries no signature of the identity's key (snapshots made before they were signed carry none), so nothing holds its database to the identity, and a restore from this page will not take it. Press Back up now for a signed one.")
	}
	return err
}

func (r *Runtime) escrowCreateHere(pass []byte) (file []byte, name string, err error) {
	if r.waiting() {
		return nil, "", errors.New("This start is DEGRADED, waiting for Ring 5. An escrow is made from a start that has completed.")
	}
	if r.w.Safe() {
		return nil, "", errors.New("This start is SAFE. An escrow is made from a normal start.")
	}
	if len(pass) < escrowMinPassphrase {
		return nil, "", fmt.Errorf("The passphrase is shorter than %d characters.", escrowMinPassphrase)
	}
	cfg := r.w.Settings()
	var c escrow.Contents
	defer c.Wipe()

	if c.IdentityKey, err = crypto.ReadKeyFile(r.w.Active(cfg.Identity).KeyPath); err != nil {
		logsink.Error("escrow.error", "the identity key does not read: %v", err)
		return nil, "", errors.New("The identity's key could not be read on this machine.")
	}
	if held, perr := crypto.ParseKeyPair(c.IdentityKey); perr != nil || r.w.DoorKey() == nil ||
		held.Fingerprint() != r.w.DoorKey().Fingerprint() {
		logsink.Error("escrow.error", "the key file read is not the running identity's key (%v); nothing was sealed", perr)
		return nil, "", errors.New("The key file on this machine is not this running identity's key, so no escrow was made.")
	}
	if c.SnapshotKey, err = os.ReadFile(r.snapshotKeyPath(cfg)); absentEntry(r.snapshotKeyPath(cfg), err) {
		reason, _ := r.absentSnapshotKey(cfg)
		return nil, "", errors.New(unencryptedForPerson(reason))
	} else if err != nil {
		logsink.Error("escrow.error", "the snapshot key does not read: %v", err)
		return nil, "", errors.New("The snapshot key could not be read on this machine.")
	}
	if c.SuccessorKey, err = escrow.NewSuccessorKey(); err != nil {
		logsink.Error("escrow.error", "the successor key could not be made: %v", err)
		return nil, "", errors.New("The escrow could not be sealed.")
	}
	sealed, err := escrow.Seal(c, pass)
	if err != nil {
		logsink.Error("escrow.error", "seal: %v", err)
		return nil, "", errors.New("The escrow could not be sealed.")
	}
	fp := r.w.DoorKey().Fingerprint()
	logsink.Info("escrow.end", "an escrow file was made for the person to save; nothing was written here and no receipt is signed until it is checked")
	return sealed, escrowFileName(fp, sealed, time.Now()), nil
}

func escrowFileName(fingerprint string, sealed []byte, at time.Time) string {
	sum := sha256.Sum256(sealed)
	return fmt.Sprintf("escrow-%s-%s-%s.age", fingerprint[:12], at.UTC().Format("20060102"), hex.EncodeToString(sum[:6]))
}

func unrecordedCheck(putBack, covered bool) string {
	switch {
	case putBack && covered:
		return "The snapshot key is put back on this machine. The record of this check could not be written; the record of the last check still names this key, so snapshots go on. Check the same file again to write it."
	case putBack:
		return "The snapshot key is put back on this machine, and the record of the check could not be written, so new snapshots must wait. Check the same escrow file again."
	case covered:
		return "The escrow file checked out. The record of this check could not be written; the record of the last check still names this key, so snapshots go on. Check the same file again to write it."
	}
	return "The escrow file checked out, but the record of the check could not be written on this machine, so new snapshots must wait."
}

func missingKeyNextStep(v dashboard.ContinuityView) string {
	const opens = "That escrow file opens, and this machine is missing its snapshot key. "
	switch {
	case v.NewKeyOpen && v.Unencrypted == store.UnencryptedOriginalKeyMissing:
		return opens + "To put the key back from this file, use \"Check it and put the key back\" on this page."
	case v.NewKeyOpen:
		return opens + "The key is not put back from a file while the record of the last escrow check does not read. To go on, use \"Start a new snapshot key\" on this page, and keep this escrow file."
	case v.UnencryptedText != "":
		return opens + v.UnencryptedText
	}
	return opens + "The key cannot be put back from it in this start."
}

const escrowMinPassphrase = 12

var writeEscrowReceipt = escrow.WriteReceipt

func (r *Runtime) escrowPutBackHere(sealed, pass []byte) (dashboard.ContinuityView, error) {
	return r.escrowCheckWith(sealed, pass, true)
}

func (r *Runtime) escrowCheckHere(sealed, pass []byte) (dashboard.ContinuityView, error) {
	return r.escrowCheckWith(sealed, pass, false)
}

func (r *Runtime) escrowCheckWith(sealed, pass []byte, putBackAsked bool) (dashboard.ContinuityView, error) {
	fail := func(msg string) (dashboard.ContinuityView, error) { return r.continuityView(), errors.New(msg) }
	if r.waiting() {
		return fail("This start is DEGRADED, waiting for Ring 5. An escrow is checked from a start that has completed.")
	}
	if r.w.Safe() {
		return fail("This start is SAFE. An escrow is checked from a normal start.")
	}
	if r.w.DoorKey() == nil {
		return fail("The identity's key is not open in this start.")
	}
	if len(sealed) == 0 || len(sealed) > escrow.MaxSealedBytes {
		return fail("That file is not an escrow file: it is empty, or larger than any escrow.")
	}
	cfg := r.w.Settings()
	c, kp, recipient, err := escrow.OpenFor(sealed, pass, r.w.DoorKey().Fingerprint())
	var other *escrow.AnotherIdentity
	switch {
	case errors.As(err, &other):
		return fail("That escrow file holds another identity's keys, not this one's.")
	case err != nil:
		return fail("That file did not open: the passphrase is wrong, or it is not an escrow file.")
	}
	defer c.Wipe()
	hostRecipient, hostErr := "", error(nil)
	if raw, rerr := os.ReadFile(r.snapshotKeyPath(cfg)); rerr == nil {
		hostRecipient, hostErr = escrow.SnapshotRecipient(raw)
		escrow.Wipe(raw)
	} else if !errors.Is(rerr, os.ErrNotExist) {
		hostErr = rerr
	}

	putBack := ""
	if putBackAsked && hostRecipient == "" && hostErr == nil && c.SnapshotKey != nil {
		said, err := r.putBackMissingSnapshotKey(cfg, c.SnapshotKey, recipient)
		if err != nil {
			return fail(err.Error())
		}
		if said != "" {
			putBack, hostRecipient = said, recipient
		}
	}
	var nc *escrow.NotCovered
	if err := escrow.Covers(recipient, hostRecipient, hostErr); errors.As(err, &nc) {
		switch nc.Why {
		case escrow.NoSnapshotKeyInEscrow:
			return fail("That escrow file opens and holds the identity's key, but no snapshot key — it was made before snapshots were encrypted. Make a new escrow file.")
		case escrow.NoSnapshotKeyOnHost:
			v := r.continuityView()
			return v, errors.New(missingKeyNextStep(v))
		case escrow.HostSnapshotKeyUnreadable:
			return fail("That escrow file opens, but the snapshot key on this machine does not read.")
		default:
			return fail("That escrow file opens, but it holds an OLDER snapshot key than the one on this machine, so it could not open snapshots made here. Make a new escrow file and check that one.")
		}
	}
	if _, published, err := writeEscrowReceipt(kp, recipient, r.w.Active(cfg.Identity).KeyPath, time.Now()); err != nil && !published {
		logsink.Error("escrow.error", "checked, and the receipt could not be written: %v", err)

		v := r.continuityView()
		return v, errors.New(unrecordedCheck(putBack != "", v.Encrypting))
	} else if err != nil {
		logsink.Warn("escrow.error", "checked, and the receipt is written with its durability not proven: %v", err)
		if putBack != "" {
			putBack += " The record of the check is written, and this machine could not confirm it is safely on its disk; the host log says why. Check the same file again to confirm it."
		} else {
			putBack = "The escrow file is checked, and the record of the check is written; this machine could not confirm it is safely on its disk. The host log says why. Check the same file again to confirm it."
		}
	}

	notAside := false
	if c.SuccessorKey != nil {
		if published, err := r.w.SetSuccessorAside(c.SuccessorKey); err != nil && !published {
			notAside = true
			logsink.Error("escrow.error", "checked, and its successor could not be set aside for the record: %v", err)
		} else if err != nil {
			logsink.Warn("escrow.error", "checked, and its successor is set aside for the record, with a warning: %v", err)
		}
	}
	logsink.Info("escrow.end", "an escrow file was checked from the dashboard: it holds this identity and this host's snapshot key; the receipt is signed")
	v := r.continuityView()
	if putBack != "" {
		v.EscrowCheckSaid = putBack
	}

	if v.Successor != nil && c.SuccessorKey == nil {

		v.Successor.Checked = "no_successor"
	} else if v.Successor != nil && notAside {
		v.Successor.Checked = "not_set_aside"
	} else if v.Successor != nil && c.SuccessorKey != nil && v.Successor.Record != "unreadable" {
		if env, err := escrow.SuccessorEnvelope(c.SuccessorKey); err == nil {
			if commitment, err := escrow.SuccessorCommitment(env); err == nil {
				if recs, err := r.w.Store().SuccessorCommitments(); err == nil {
					v.Successor.Checked = checkedAgainst(recs, commitment)
					if v.Successor.Checked == "recorded_not_in_force" && !r.anchoring() {

						v.Successor.Checked = "not_in_force_no_witness"
					}
				}
			}
		}
	}
	return v, nil
}

func (r *Runtime) successorView(cfg Settings) *dashboard.ContinuitySuccessor {
	st := r.w.Store()
	if st == nil {
		return nil
	}
	sv := &dashboard.ContinuitySuccessor{Record: "none", SetAside: "none"}
	recs, rerr := st.SuccessorCommitments()
	switch {
	case rerr != nil:
		sv.Record = "unreadable"
	case len(recs) > 0 && recs[len(recs)-1].Witnessed:
		sv.Record = "witnessed"
	case len(recs) > 0 && !r.anchoring():

		sv.Record = "recorded_no_witness"
	case len(recs) > 0:
		sv.Record = "recorded"
	}
	aside, aerr := escrow.SuccessorSetAside(r.w.Active(cfg.Identity).KeyPath)
	switch {
	case aerr != nil:
		sv.SetAside = "unreadable"
	case aside != "" && rerr != nil:

		sv.SetAside = "unknown"
	case aside != "" && !carries(recs, aside) && !r.anchoring():

		sv.SetAside = "no_witness"
	case aside != "" && !carries(recs, aside):
		sv.SetAside = "waiting"
	}
	return sv
}

func (r *Runtime) anchoring() bool { return r.w.Anchoring != nil && r.w.Anchoring() }

func checkedAgainst(recs []store.SuccessorRecord, commitment string) string {
	switch {
	case len(recs) > 0 && recs[len(recs)-1].Commitment == commitment:
		return "in_force"
	case carries(recs, commitment):
		return "recorded_not_in_force"
	}
	return "to_be_recorded"
}

func carries(recs []store.SuccessorRecord, commitment string) bool {
	for _, rec := range recs {
		if rec.Commitment == commitment {
			return true
		}
	}
	return false
}
