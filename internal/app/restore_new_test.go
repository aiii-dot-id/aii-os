package app

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const newMachinePass = "correct horse battery staple"

type leftTheOldMachine struct {
	escrowFile    []byte
	snapshotName  string
	snapshotBytes []byte
	through       uint64
	identity      string
}

var oldMachines struct {
	mine, other         leftTheOldMachine
	mineOnce, otherOnce sync.Once
}

func oldMachine(t *testing.T) leftTheOldMachine {
	t.Helper()
	return builtOnce(t, &oldMachines.mineOnce, &oldMachines.mine)
}

func anotherOldMachine(t *testing.T) leftTheOldMachine {
	t.Helper()
	oldMachine(t)
	return builtOnce(t, &oldMachines.otherOnce, &oldMachines.other)
}

func builtOnce(t *testing.T, once *sync.Once, slot *leftTheOldMachine) leftTheOldMachine {
	t.Helper()
	once.Do(func() { *slot = oldMachineLiving(t, nil, nil) })
	if slot.identity == "" {
		t.Fatal("rig: the shared old machine was not built; the test that built it first says why")
	}
	return *slot
}

func oldMachineLiving(t *testing.T, before, after func(*App)) leftTheOldMachine {
	t.Helper()
	r := newRestoreRig(t)
	a := r.boot(t)
	defer stopApp(t, a)
	for i := 0; i < 3; i++ {
		appendFixtureEvent(t, a, r.keyPath, "exp_old_"+string(rune('a'+i)))
	}
	if before != nil {
		before(a)
	}
	file, _, err := continuityDoor(a).EscrowCreate([]byte(newMachinePass))
	if err != nil {
		t.Fatalf("the old machine's escrow: %v", err)
	}
	if _, err := continuityDoor(a).EscrowCheck(file, []byte(newMachinePass)); err != nil {
		t.Fatalf("the old machine's escrow check: %v", err)
	}
	made, err := askedSnapshot(t, a)
	if err != nil || !made.Encrypted {
		t.Fatalf("the old machine's snapshot must be encrypted: %+v %v", made, err)
	}
	raw, err := os.ReadFile(filepath.Join(a.backupsDir(a.configSnapshot()), made.Name))
	if err != nil {
		t.Fatal(err)
	}
	if after != nil {
		after(a)
	}
	return leftTheOldMachine{escrowFile: file, snapshotName: made.Name, snapshotBytes: raw, through: made.Record, identity: a.keyPair.Fingerprint()}
}

func blankMachine(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := safebootConfig(t, dir, "New", filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
	a := New(cfg)
	if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
		t.Fatalf("rig: a blank machine must be a first boot: %v %v", choice, err)
	}
	return a, dir
}

func blankMachineInTheStockLayout(t *testing.T) (*App, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return blankMachineWithIdentityIn(t, home, filepath.Join(home, "data")), home
}

func blankMachineWithIdentityIn(t *testing.T, home, dataDir string) *App {
	t.Helper()
	cfg := safebootConfig(t, home, "New", filepath.Join(dataDir, "identity.sec"), filepath.Join(dataDir, "ledger.jsonl"), filepath.Join(dataDir, "aii.db"))
	a := New(cfg)
	if _, err := a.claimBeforeStart(); err != nil {
		t.Fatalf("rig: the start's claim: %v", err)
	}
	if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
		stopApp(t, a)
		t.Fatalf("rig: a blank machine must be a first boot: %v %v", choice, err)
	}
	return a
}

func restoredThroughTheNewMachineDoor(t *testing.T, a *App, left leftTheOldMachine) {
	t.Helper()
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatalf("the keys: %v", err)
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatalf("the snapshot's upload: %v", err)
	}
	done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
	if err != nil || done.Identity != left.identity || done.RestoredTo != left.through {
		t.Fatalf("THE RESTORE: %+v %v", done, err)
	}
	if _, safe := a.SafeMode(); safe || !a.live.Load() {
		t.Fatal("the restored identity is not running")
	}
}

type backupAfterTheRestore struct {
	keptBefore    []string
	made          []dashboard.ContinuitySnapshot
	published     []bool
	carried       []byte
	backups       string
	passRefusals  []string
	carriedErr    error
	guardRefusals []string
}

var snapshotGuardRefusals = []string{
	"no private snapshot workspace",
	"the live ledger and database must share the installation’s private data directory",
	"no snapshot was made",
}

func isSnapshotGuardRefusal(line string) bool {
	for _, words := range snapshotGuardRefusals {
		if strings.Contains(line, words) {
			return true
		}
	}
	return false
}

func backUpAfterANewMachineRestore(t *testing.T, a *App, left leftTheOldMachine) backupAfterTheRestore {
	t.Helper()
	stopped := false
	defer func() {
		if !stopped {
			stopApp(t, a)
		}
	}()
	startFirstbootDashboardForTest(t, a)
	log := logsink.CaptureForTest(t)
	restoredThroughTheNewMachineDoor(t, a, left)
	var got backupAfterTheRestore
	backups := a.backupsDir(a.configSnapshot())
	entries, err := os.ReadDir(backups)
	if err != nil {
		t.Fatalf("the backup directory after the restore: %v", err)
	}
	for _, e := range entries {
		got.keptBefore = append(got.keptBefore, e.Name())
	}
	atPass := len(log.Lines())
	maintenancePass(t, a)
	passLines := log.Lines()[atPass:]
	for _, s := range continuityDoor(a).View().Snapshots {
		if slices.Contains(got.keptBefore, s.Name) {
			continue
		}
		st, err := os.Lstat(filepath.Join(backups, s.Name))
		got.made = append(got.made, s)
		got.published = append(got.published, err == nil && st.Mode().IsRegular())
	}
	got.carried, got.carriedErr = os.ReadFile(filepath.Join(backups, left.snapshotName))
	got.backups = backups
	stopApp(t, a)
	stopped = true
	for _, line := range log.Lines() {
		if isSnapshotGuardRefusal(line) {
			got.guardRefusals = append(got.guardRefusals, line)
		}
	}
	for _, line := range passLines {
		if isSnapshotGuardRefusal(line) {
			got.passRefusals = append(got.passRefusals, line)
		}
	}
	return got
}

func TestAnIdentityRestoredInTheStockLayoutBacksUpAgain(t *testing.T) {
	left := oldMachine(t)
	a, home := blankMachineInTheStockLayout(t)
	got := backUpAfterANewMachineRestore(t, a, left)

	if len(got.made) != 1 {
		t.Errorf("THE RESTORED IDENTITY'S PASS PUBLISHED %d NEW SNAPSHOT(S), want one: %+v (kept before it: %v)", len(got.made), got.made, got.keptBefore)
	}
	for i, s := range got.made {
		if !s.Encrypted || !strings.HasSuffix(s.Name, ".tar.age") || !got.published[i] {
			t.Errorf("THE NEW SNAPSHOT IS NOT AN ENCRYPTED FILE IN THE BACKUP DIRECTORY: %+v published=%v", s, got.published[i])
		}
	}
	if got.carriedErr != nil || !bytes.Equal(got.carried, left.snapshotBytes) {
		t.Errorf("THE SNAPSHOT CARRIED FROM THE OLD MACHINE IS NOT KEPT AS IT CAME (%s): %v", left.snapshotName, got.carriedErr)
	}
	t.Logf("STOCK_CARRIED name=%s sha256_before=%x sha256_after=%x", left.snapshotName, sha256.Sum256(left.snapshotBytes), sha256.Sum256(got.carried))
	for _, s := range got.made {
		fresh, err := os.ReadFile(filepath.Join(got.backups, s.Name))
		if err != nil || bytes.Equal(fresh, left.snapshotBytes) || len(fresh) == 0 {
			t.Errorf("THE NEW SNAPSHOT %s IS NOT A DISTINCT FILE THIS PASS WROTE: %v", s.Name, err)
			continue
		}
		t.Logf("STOCK_NEW name=%s sha256=%x", s.Name, sha256.Sum256(fresh))
	}
	if len(got.guardRefusals) != 0 {
		t.Errorf("THE BACKUP GUARD REFUSED THE RESTORED IDENTITY'S WORKSPACE:\n%s", strings.Join(got.guardRefusals, "\n"))
	}
	if private, err := fileperm.IsOwnerOnlyDir(filepath.Join(home, "data")); err != nil || !private {
		t.Errorf("<home>/data is not the owner's alone: %v %v", private, err)
	}
}

func TestAnIdentityRestoredBesideItsConfigurationIsRefusedABackupControl(t *testing.T) {
	left := oldMachine(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := blankMachineWithIdentityIn(t, home, home)
	got := backUpAfterANewMachineRestore(t, a, left)

	if len(got.made) != 0 || len(got.passRefusals) == 0 {
		t.Fatalf("THE CONTROL DOES NOT DISCRIMINATE: outside the stock layout the pass published %d snapshot(s) %+v and its guard logged %d refusal(s)", len(got.made), got.made, len(got.passRefusals))
	}
	t.Logf("control: new snapshots %d; the pass's guard logged %d refusal(s), the first: %s", len(got.made), len(got.passRefusals), got.passRefusals[0])
}

func TestASnapshotMadeBeforeSigningIsRestoredAtFirstBootsDoor(t *testing.T) {
	var key []byte
	left := oldMachineLiving(t, func(old *App) {
		key, _ = continuitytest.SnapshotKey(t, old.configSnapshot().Identity.KeyPath)
	}, nil)
	carried := filepath.Join(t.TempDir(), left.snapshotName)
	if err := os.WriteFile(carried, left.snapshotBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := continuitytest.Unsign(carried, key); err != nil {
		t.Fatal(err)
	}
	unsigned, err := os.ReadFile(carried)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := blankMachine(t)
	defer stopApp(t, a)
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(unsigned)); err != nil {
		t.Fatal(err)
	}
	done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
	if err != nil || done.RestoredTo != left.through || !a.live.Load() {
		t.Fatalf("A SNAPSHOT MADE BEFORE SIGNING WAS REFUSED AT FIRST BOOT'S DOOR: %+v %v", done, err)
	}
	if v := continuityDoor(a).View(); !strings.Contains(v.Restored, "carried no signature of the identity's key") {
		t.Errorf("THE PAGE DOES NOT SAY THE SNAPSHOT WAS UNSIGNED: %q", v.Restored)
	}
}

func TestAnIdentityIsRestoredOnAMachineThatNeverHeldIt(t *testing.T) {
	left := oldMachine(t)
	a, dir := blankMachine(t)
	defer stopApp(t, a)
	first := startFirstbootDashboardForTest(t, a)

	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err == nil {
		t.Fatal("a snapshot was accepted before any key was in place")
	}
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte("not the passphrase at all")); err == nil {
		t.Fatal("an escrow opened under the wrong passphrase")
	}
	if _, err := os.Stat(filepath.Join(dir, "identity.sec")); !os.IsNotExist(err) {
		t.Fatal("a failed first act wrote a key")
	}
	keys, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass))
	if err != nil || keys.Identity != left.identity || !keys.HoldsSnapshotKey {
		t.Fatalf("the keys: %+v %v", keys, err)
	}

	restoredKey, err := crypto.LoadKeyPair(filepath.Join(dir, "identity.sec"))
	if err != nil {
		t.Fatal(err)
	}
	_, hostRecipient := continuitytest.SnapshotKey(t, filepath.Join(dir, "identity.sec"))
	if err := continuitytest.CheckedReceipt(filepath.Join(dir, "identity.sec"), restoredKey.PublicKeyBytes(), hostRecipient); err != nil {
		t.Fatalf("THE NEW-MACHINE DOOR SIGNED NO ESCROW RECEIPT that this identity's key holds for the snapshot key now on this host: snapshots made here would not be encrypted (%v)", err)
	}

	if choice, err := New(a.cfg).chooseBoot(); err != nil || choice != bootFirstboot {
		t.Fatalf("AN INTERRUPTED RESTORE WOULD BE REFUSED AT THE NEXT START: %v %v", choice, err)
	}

	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Errorf("the first act made twice: %v", err)
	}

	for _, bad := range []string{"../" + left.snapshotName, "ledger.tar.age", "ledger-20260920T101500Z-seq7.tar.age.exe", ""} {
		if err := a.continuity.NewMachineUpload(bad, "", bytes.NewReader(left.snapshotBytes)); err == nil {
			t.Errorf("a snapshot was accepted under the name %q", bad)
		}
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatalf("the snapshot's upload: %v", err)
	}
	done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
	if err != nil {
		t.Fatalf("THE RESTORE: %v", err)
	}
	if done.Identity != left.identity || done.RestoredTo != left.through || a.ledger == nil || a.ledger.LastSeq() != left.through+saidRestore {
		t.Fatalf("restored %+v, want identity %s through %d", done, left.identity, left.through)
	}
	if _, safe := a.SafeMode(); safe || !a.live.Load() {
		t.Fatal("the restored identity is not running")
	}
	if continuity.RestoringOnNewMachine(continuitySettingsOf(a.configSnapshot())) {
		t.Error("the marker outlived the restore it guarded")
	}

	if fileExists(filepath.Join(dir, "restore-new-machine")) || !fileExists(filepath.Join(a.backupsDir(a.configSnapshot()), left.snapshotName)) {
		t.Error("the snapshot the door received is not among the identity's kept snapshots, or the door's directory outlived the restore")
	}
	if sets := continuityDoor(a).View().SetAside; len(sets) != 0 {
		t.Errorf("nothing was here, and the page would say something was set aside: %+v", sets)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, continuity.RestoreStagePrefix+"*")); len(left) != 0 {
		t.Errorf("staging was left behind: %v", left)
	}

	appendFixtureEvent(t, a, filepath.Join(dir, "identity.sec"), "exp_on_the_new_machine")
	if a.ledger.LastSeq() != left.through+saidRestore+1 {
		t.Fatalf("an append after the restore landed at %d", a.ledger.LastSeq())
	}
	if a.dashboard != first {
		t.Fatal("restore replaced the firstboot dashboard instead of wiring it")
	}
	assertLiveDashboardSinks(t, a)
}

func TestARestoreOnANewMachineSendsNothingItBroughtBackAgain(t *testing.T) {
	var deadline int64
	left := oldMachineLiving(t, func(a *App) { deadline = waitingAtTheSnapshot(t, a) }, func(a *App) { sentAfterTheSnapshot(t, a) })
	a, _ := blankMachine(t)
	stopped := false
	defer func() {
		if !stopped {
			stopApp(t, a)
		}
	}()
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	contact(t, a, Contact{Name: "friend", Channel: "primary", Address: "friend@example.test"})
	if done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil); err != nil || done.RestoredTo != left.through {
		t.Fatalf("the restore: %+v %v", done, err)
	}
	if sets := continuityDoor(a).View().SetAside; len(sets) != 0 {
		t.Fatalf("rig: something was set aside on a machine that held nothing: %+v", sets)
	}
	settled := settledByTheRestore(t, a, left.snapshotName, deadline)
	if err := a.store.AddOutboxMessage("msg_since", "peer", "friend", "written after the restore", nil); err != nil {
		t.Fatal(err)
	}
	stopApp(t, a)
	stopped = true

	c := New(a.cfg)
	if err := startLiveForTest(c); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, c)
	settledOnce(t, c, settled)
}

func TestASnapshotOfAnotherIdentityIsNotRestoredUnderTheseKeys(t *testing.T) {
	mine, other := oldMachine(t), anotherOldMachine(t)
	a, dir := blankMachine(t)
	defer stopApp(t, a)
	if _, err := a.continuity.NewMachineKeys(mine.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(other.snapshotName, "", bytes.NewReader(other.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	_, err := a.continuity.NewMachineRestore(t.Context(), other.snapshotName, nil)
	if err == nil || !strings.Contains(err.Error(), "NOT restored") {
		t.Fatalf("ANOTHER IDENTITY'S SNAPSHOT WAS RESTORED: %v", err)
	}
	if fileExists(filepath.Join(dir, "ledger.jsonl")) || a.live.Load() {
		t.Fatal("a refused restore put something in place")
	}
	if !continuity.RestoringOnNewMachine(continuitySettingsOf(a.configSnapshot())) {
		t.Fatal("a refused restore closed the door: the next start would refuse first boot")
	}
	if err := a.continuity.NewMachineUpload(mine.snapshotName, "", bytes.NewReader(mine.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	if done, err := a.continuity.NewMachineRestore(t.Context(), mine.snapshotName, nil); err != nil || done.RestoredTo != mine.through {
		t.Fatalf("the right snapshot after a wrong one: %+v %v", done, err)
	}
}

func TestTheNewMachineDoorRefusesWhatIsNotItsToDo(t *testing.T) {
	left := oldMachine(t)

	a, dir := blankMachine(t)
	defer stopApp(t, a)
	other := anotherOldMachine(t)
	otherKey, _, err := continuitytest.EscrowedKey(other.escrowFile, []byte(newMachinePass))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.sec"), otherKey, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err == nil || !strings.Contains(err.Error(), "never written over") {
		t.Fatalf("A KEY WAS WRITTEN OVER, or the refusal does not say why: %v", err)
	}

	b, _ := blankMachine(t)
	defer stopApp(t, b)
	if _, err := b.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	plain := "ledger-20260920T101500Z-seq7"
	for _, member := range []string{"../identity.sec", "witness-keys/../../x.json", "notes.txt", "aii.db-wal"} {
		if err := b.continuity.NewMachineUpload(plain, member, strings.NewReader("x")); err == nil {
			t.Errorf("a snapshot's folder accepted %q", member)
		}
	}
	if err := b.continuity.NewMachineUpload(plain, "ledger.jsonl", strings.NewReader("x")); err != nil {
		t.Errorf("a snapshot's own member was refused: %v", err)
	}
	if _, err := b.continuity.NewMachineRestore(t.Context(), plain, nil); err == nil || !strings.Contains(err.Error(), "checksum list is missing") {
		t.Errorf("a folder that did not arrive whole: %v", err)
	}
}

func TestTheRightSnapshotArrivesAfterAWrongOneOfTheSameName(t *testing.T) {
	mine, other := oldMachine(t), anotherOldMachine(t)
	a, dir := blankMachine(t)
	defer stopApp(t, a)
	if _, err := a.continuity.NewMachineKeys(mine.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	name := mine.snapshotName
	if err := a.continuity.NewMachineUpload(name, "", bytes.NewReader(other.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.continuity.NewMachineRestore(t.Context(), name, nil); err == nil {
		t.Fatal("another identity's snapshot was restored")
	}
	if err := a.continuity.NewMachineUpload(name, "", bytes.NewReader(mine.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	received := filepath.Join(dir, "restore-new-machine")
	if got, err := os.ReadFile(filepath.Join(received, name)); err != nil || !bytes.Equal(got, mine.snapshotBytes) {
		t.Fatalf("THE WRONG BYTES KEPT THE NAME: what is there is not what just arrived (%v)", err)
	}
	if entries, _ := os.ReadDir(received); len(entries) != 1 {
		t.Errorf("the door's directory holds more than the snapshot that arrived last: %v", entries)
	}
	if kept := continuityDoor(a).View().Snapshots; len(kept) != 0 {
		t.Errorf("what the door received reads as an identity's kept snapshot before any restore: %+v", kept)
	}
	done, err := a.continuity.NewMachineRestore(t.Context(), name, nil)
	if err != nil || done.RestoredTo != mine.through || !fileExists(filepath.Join(dir, "ledger.jsonl")) {
		t.Fatalf("the right snapshot under the same name: %+v %v", done, err)
	}
	if got, err := os.ReadFile(filepath.Join(a.backupsDir(a.configSnapshot()), name)); err != nil || !bytes.Equal(got, mine.snapshotBytes) {
		t.Fatalf("the restored snapshot is not the identity's kept snapshot: %v", err)
	}
}

func TestAFolderSentAgainReplacesTheOneThatTookItsName(t *testing.T) {
	left := oldMachine(t)
	a, dir := blankMachine(t)
	defer stopApp(t, a)
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	const plain = "ledger-20260920T101500Z-seq7"
	published := filepath.Join(dir, "restore-new-machine", plain, "ledger.jsonl")
	for _, sent := range []string{"the first", "the second"} {
		for member, body := range map[string]string{"ledger.jsonl": sent, "SHA256SUMS": "x"} {
			if err := a.continuity.NewMachineUpload(plain, member, strings.NewReader(body)); err != nil {
				t.Fatal(err)
			}
		}
		_, err := a.continuity.NewMachineRestore(t.Context(), plain, nil)
		if err == nil || strings.Contains(err.Error(), "could not be kept") {
			t.Fatalf("%s folder: it must take its name and fail only its proof: %v", sent, err)
		}
		if got, _ := os.ReadFile(published); string(got) != sent {
			t.Fatalf("THE FOLDER UNDER THE NAME IS NOT THE ONE SENT LAST: %q, want %q", got, sent)
		}
	}
}

func TestKeysAreNotReportedInPlaceOverAFilesystemFailure(t *testing.T) {

	mine := oldMachine(t)
	for _, tc := range []struct {
		what   string
		breaks func(t *testing.T, a *App)
		says   string
	}{
		{"a directory where the identity's key goes", func(t *testing.T, a *App) {
			if err := os.MkdirAll(a.configSnapshot().Identity.KeyPath, 0o700); err != nil {
				t.Fatal(err)
			}
		}, "does not read as a key"},
		{"a directory where the snapshot key goes", func(t *testing.T, a *App) {
			if err := os.MkdirAll(a.continuity.SnapshotKeyPathForTest(), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "snapshot key goes"},
		{"the key's directory is a file", func(t *testing.T, a *App) {
			a.cfgMu.Lock()
			a.cfg.Identity.KeyPath = filepath.Join(a.cfg.Identity.KeyPath+".d", "identity.sec")
			keyDir := filepath.Dir(a.cfg.Identity.KeyPath)
			a.cfgMu.Unlock()
			if err := os.WriteFile(keyDir, []byte("not a directory"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, lookingThroughAFileSays()},
	} {
		t.Run(tc.what, func(t *testing.T) {
			a, _ := blankMachine(t)
			defer stopApp(t, a)
			tc.breaks(t, a)
			got, err := a.continuity.NewMachineKeys(mine.escrowFile, []byte(newMachinePass))
			if err == nil {
				t.Fatalf("THE KEYS WERE REPORTED IN PLACE (%+v) over %s", got, tc.what)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("the refusal does not say what was met (%q): %v", tc.says, err)
			}
			if got.Identity != "" || got.HoldsSnapshotKey {
				t.Errorf("a refusal reported keys: %+v", got)
			}
		})
	}
}

func lookingThroughAFileSays() string {
	if runtime.GOOS == "windows" {
		return "could not be made"
	}
	return "cannot be looked at"
}

func TestAKeyThatDoesNotReadBackIsNotInPlace(t *testing.T) {
	mine := oldMachine(t)
	a, _ := blankMachine(t)
	defer stopApp(t, a)
	a.continuity.AfterKeyPublished = func(path string) {
		if err := os.WriteFile(path, []byte("what the disk gave back"), 0o600); err != nil {
			t.Errorf("rig: %v", err)
		}
	}
	got, err := a.continuity.NewMachineKeys(mine.escrowFile, []byte(newMachinePass))
	a.continuity.AfterKeyPublished = nil
	if err == nil {
		t.Fatalf("THE KEYS WERE REPORTED IN PLACE over a key that does not read back: %+v", got)
	}
	if !strings.Contains(err.Error(), "does not read back") {
		t.Errorf("the refusal does not say what happened: %v", err)
	}
	if got.Identity != "" || got.HoldsSnapshotKey {
		t.Errorf("a refusal reported keys: %+v", got)
	}
	if !continuity.RestoringOnNewMachine(continuitySettingsOf(a.configSnapshot())) {
		t.Error("the door closed on a refusal: the person cannot try again")
	}
}

func TestARestoreOnANewMachineWhoseStartStopsAtAPageSaysSo(t *testing.T) {
	left := oldMachine(t)
	dir := t.TempDir()
	cfg := safebootConfig(t, dir, "New", filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
	cfg.LLM = LLMConfig{Provider: "an-entry-that-is-not-there", Model: "m"}
	a := New(cfg)
	defer stopApp(t, a)
	if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
		t.Fatalf("rig: a blank machine must be a first boot: %v %v", choice, err)
	}
	startFirstbootDashboardForTest(t, a)
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
	const said = "The identity is restored, and its start stopped in SAFE. Reload this page: it is the identity's own now, and it says what stopped the start and what to put right."
	if err == nil || err.Error() != said {
		t.Fatalf("A RESTORE WHOSE START STOPPED AT A PAGE WAS NOT SAID AS SUCH: %+v, %v", done, err)
	}
	reason, safe := a.SafeMode()
	if !safe || !strings.Contains(reason, safePostures[safeCouldNotStart].what) || !strings.Contains(reason, "LLM substrate: ") {
		t.Fatalf("the restored identity is not at the page of a start that could not complete: safe=%v %s", safe, reason)
	}
	if !fileExists(filepath.Join(dir, "ledger.jsonl")) {
		t.Fatal("the record the restore put in place is not there")
	}
}

func TestAnUploadThatStopsArrivingIsEnded(t *testing.T) {
	left := oldMachine(t)
	a, dir := blankMachine(t)
	defer stopApp(t, a)
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	a.cfgMu.Lock()
	a.cfg.Maintenance.RestoreUploadIdleSeconds = 1
	a.cfgMu.Unlock()
	d := startFirstbootDashboardForTest(t, a)
	scheme, addr, _ := strings.Cut(d.Origin(), "://")
	var conn net.Conn
	var err error
	if scheme == "https" {
		conn, err = tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	} else {
		conn, err = net.Dial("tcp", addr)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	head := fmt.Sprintf("POST /restore/upload?snapshot=%s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nSec-Fetch-Site: same-origin\r\nContent-Length: %d\r\n\r\n",
		left.snapshotName, addr, d.Origin(), len(left.snapshotBytes))
	if _, err := io.WriteString(conn, head); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		status int
		body   string
		err    error
	}
	answered := make(chan answer, 1)
	go func() {
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			answered <- answer{err: err}
			return
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		answered <- answer{status: resp.StatusCode, body: string(body), err: err}
	}()

	arriving := func() []string {
		var work []string
		filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err == nil && strings.HasPrefix(e.Name(), continuity.SnapshotWorkPrefix) {
				work = append(work, path)
			}
			return nil
		})
		return work
	}

	for i := 0; i < 7; i++ {
		if _, err := conn.Write(left.snapshotBytes[i : i+1]); err != nil {
			t.Fatalf("byte %d of an upload still arriving could not be sent: %v", i, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	select {
	case got := <-answered:
		t.Fatalf("AN UPLOAD WHOSE BYTES WERE STILL ARRIVING WAS ENDED: %d %q %v", got.status, got.body, got.err)
	default:
	}
	if len(arriving()) == 0 {
		t.Fatal("rig: nothing of the upload is on this machine while it arrives")
	}

	var got answer
	select {
	case got = <-answered:
	case <-time.After(15 * time.Second):
		t.Fatal("AN UPLOAD THAT STOPPED ARRIVING WAS NEVER ENDED: it lasts for as long as the peer keeps the connection")
	}
	if got.err != nil || got.status != http.StatusBadRequest || !strings.Contains(got.body, "No part of the snapshot arrived for a second, so this machine stopped receiving it and removed what had arrived.") ||
		!strings.Contains(got.body, "maintenance.restore_upload_idle_seconds") {
		t.Fatalf("the page is not told why its upload ended and what to do: %d %q %v", got.status, got.body, got.err)
	}
	if work := arriving(); len(work) != 0 {
		t.Fatalf("WHAT ARRIVED OF AN UPLOAD THAT WAS ENDED IS STILL HERE: %v", work)
	}

	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatalf("the snapshot sent again: %v", err)
	}
}
