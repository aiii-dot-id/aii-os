package continuitytest

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
)

func EscrowedKey(sealed, passphrase []byte) (keyFile []byte, fingerprint string, err error) {
	c, kp, err := escrow.Open(sealed, passphrase)
	if err != nil {
		return nil, "", err
	}
	defer c.Wipe()

	keyFile, fingerprint = append([]byte(nil), c.IdentityKey...), kp.Fingerprint()
	return keyFile, fingerprint, nil
}

func SnapshotKey(t testing.TB, keyPath string) (key []byte, recipient string) {
	t.Helper()
	key, err := os.ReadFile(escrow.SnapshotKeyPath(keyPath))
	if err != nil {
		t.Fatalf("the boot made no snapshot key: %v", err)
	}
	recipient, err = escrow.SnapshotRecipient(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, recipient
}

func CheckedEscrow(t testing.TB, keyPath string, kp *crypto.KeyPair, recipient string) {
	t.Helper()
	r, err := escrow.SignReceipt(kp, recipient, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	if err := os.WriteFile(escrow.ReceiptPath(keyPath), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func FreshSnapshotKey(t testing.TB) []byte {
	t.Helper()
	key, err := escrow.NewSnapshotKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func SealedWith(t testing.TB, keyFile, snapshotKey, passphrase []byte) []byte {
	t.Helper()
	successor, err := escrow.NewSuccessorKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := escrow.Seal(escrow.Contents{IdentityKey: keyFile, SnapshotKey: snapshotKey, SuccessorKey: successor}, passphrase)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func SealedBeforeTheSuccessor(t testing.TB, keyFile, snapshotKey, passphrase []byte) []byte {
	t.Helper()
	var plain bytes.Buffer
	tw := tar.NewWriter(&plain)
	for _, m := range []struct {
		name string
		data []byte
	}{{escrow.MemberIdentityKey, keyFile}, {escrow.MemberSnapshotKey, snapshotKey}} {
		if err := tw.WriteHeader(&tar.Header{Name: m.name, Mode: 0o600, Size: int64(len(m.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := age.NewScryptRecipient(string(passphrase))
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(escrow.WorkFactor)
	var sealed bytes.Buffer
	w, err := age.Encrypt(&sealed, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return sealed.Bytes()
}

func CheckedReceipt(keyPath string, pub []byte, recipient string) error {
	raw, err := os.ReadFile(escrow.ReceiptPath(keyPath))
	if err != nil {
		return err
	}
	var r escrow.Receipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("the receipt does not read: %w", err)
	}
	return r.Verify(pub, recipient)
}

func Members(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file — a snapshot holds nothing else", d.Name())
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); rel != escrow.SumsName {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

func CheckSums(dir string) error {
	present, err := Members(dir)
	if err != nil {
		return err
	}
	return escrow.CheckSums(dir, present)
}

func Unsign(path string, snapshotKey []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return unsignSet(path)
	}
	work, err := os.MkdirTemp(filepath.Dir(path), ".unsign-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	set := filepath.Join(work, "set")
	names, err := escrow.OpenSnapshot(path, snapshotKey, set)
	if err != nil {
		return err
	}
	if err := unsignSet(set); err != nil {
		return err
	}
	var kept []string
	for _, n := range names {
		if n != escrow.SumsSigName {
			kept = append(kept, n)
		}
	}
	recipient, err := escrow.SnapshotRecipient(snapshotKey)
	if err != nil {
		return err
	}
	again := filepath.Join(work, "again"+escrow.SnapshotSuffix)
	if err := escrow.EncryptSnapshot(set, kept, recipient, again); err != nil {
		return err
	}
	return os.Rename(again, path)
}

func unsignSet(set string) error {
	sumsPath := filepath.Join(set, escrow.SumsName)
	sums, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	signed, named := escrow.SignedPart(sums)
	if !named {
		return fmt.Errorf("%s names no signature", sumsPath)
	}
	if err := os.WriteFile(sumsPath, signed, 0o600); err != nil {
		return err
	}
	return os.Remove(filepath.Join(set, escrow.SumsSigName))
}

func SetSuccessorAside(t testing.TB, keyPath string) (commitment string, pending []byte) {
	t.Helper()
	key, err := escrow.NewSuccessorKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := escrow.SetSuccessorAside(key, keyPath); err != nil {
		t.Fatal(err)
	}
	if pending, err = os.ReadFile(SuccessorPendingPath(keyPath)); err != nil {
		t.Fatal(err)
	}
	if commitment, err = escrow.SuccessorCommitment(pending); err != nil {
		t.Fatal(err)
	}
	return commitment, pending
}

func SuccessorPendingPath(keyPath string) string { return escrow.SuccessorPendingPath(keyPath) }

func SuccessorFilesBeside(t testing.TB, keyPath string) []string {
	t.Helper()
	var out []string
	for _, n := range []string{escrow.SuccessorPendingFileName, "successor-claimed.json"} {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(keyPath), n)); err == nil {
			out = append(out, n)
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	return out
}

func SetUnusableSuccessorAside(t testing.TB, keyPath string) {
	t.Helper()
	junk := bytes.Repeat([]byte{7}, 64)
	sum := sha256.Sum256(junk)
	raw, err := json.Marshal(map[string]string{"kind": "aii.successor_key", "algorithm": crypto.SigAlg,
		"public_key": base64.StdEncoding.EncodeToString(junk), "fingerprint": hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SuccessorPendingPath(keyPath), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func SuccessorKey(t testing.TB) []byte {
	t.Helper()
	key, err := escrow.NewSuccessorKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

const SnapshotSuffix = escrow.SnapshotSuffix

func Wipe(b []byte) { escrow.Wipe(b) }

func OpenSnapshot(src string, key []byte, dst string) error {
	_, err := escrow.OpenSnapshot(src, key, dst)
	return err
}
