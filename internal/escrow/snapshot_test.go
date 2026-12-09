package escrow

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"filippo.io/age"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

// provedSet is a small stand-in for what the daily pass proves: a tail, a
// database, a key in a subdirectory, and the checksum list.
func provedSet(t *testing.T) (dir string, names []string, sums map[string]string) {
	t.Helper()
	dir = t.TempDir()
	files := map[string][]byte{
		"ledger.jsonl":        []byte("{\"entry\":1}\n{\"entry\":2}\n"),
		"aii.db":              bytes.Repeat([]byte("every conversation, in the clear "), 40000), // > 1 MiB: more than one age chunk
		"witness-keys/k.json": []byte(`{"key":"public"}`),
	}
	names = []string{"ledger.jsonl", "aii.db", "witness-keys/k.json"}
	sums = map[string]string{}
	for _, n := range names {
		p := filepath.Join(dir, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, files[n], 0o600); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(files[n])
		sums[n] = hex.EncodeToString(h[:])
	}
	return dir, names, sums
}

func snapshotKey(t *testing.T) (key []byte, recipient string) {
	t.Helper()
	key, err := NewSnapshotKey()
	if err != nil {
		t.Fatal(err)
	}
	recipient, err = SnapshotRecipient(key)
	if err != nil || !strings.HasPrefix(recipient, "age1pq1") {
		t.Fatalf("a new snapshot key is not one post-quantum identity: %q %v", recipient, err)
	}
	return key, recipient
}

// THE STOCK TOOL OPENS IT: this test reads the file with age's library and
// the standard tar reader and nothing of ours, which is what
// `age -d -i snapshot.key f | tar x` does. Nothing of the snapshot is in
// the file in the clear, and the verifier and the unpacker agree with it.
func TestAnEncryptedSnapshotIsAgesOwnFormatAroundATar(t *testing.T) {
	dir, names, sums := provedSet(t)
	key, recipient := snapshotKey(t)
	dst := filepath.Join(t.TempDir(), "ledger-20260919T040000Z-seq2"+SnapshotSuffix)
	if err := EncryptSnapshot(dir, names, recipient, dst); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(dst)
	if bytes.Contains(raw, []byte("every conversation")) || bytes.Contains(raw, []byte("ledger.jsonl")) {
		t.Fatal("THE SNAPSHOT, OR ITS FILE NAMES, ARE IN THE FILE IN THE CLEAR")
	}
	// The mode closes it on unix. On Windows nothing restricts this file —
	// it is ciphertext, held as the ledger and database beside it are — so
	// it holds what its folder hands down, and that must grant no one else.
	if ok, err := fileperm.IsClosedToOthers(dst); err != nil || !ok {
		t.Fatalf("readable by others: %v", err)
	}
	ids, err := age.ParseIdentities(bytes.NewReader(key))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := age.Decrypt(bytes.NewReader(raw), ids...)
	if err != nil {
		t.Fatalf("age itself does not open it: %v", err)
	}
	tr := tar.NewReader(plain)
	for i := 0; ; i++ {
		h, err := tr.Next()
		if err == io.EOF {
			if i != len(names) {
				t.Fatalf("%d members, want %d", i, len(names))
			}
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		sum := sha256.Sum256(body)
		if h.Name != names[i] || hex.EncodeToString(sum[:]) != sums[h.Name] || h.Uid != 0 || h.Uname != "" || !h.ModTime.IsZero() && h.ModTime.Unix() != 0 {
			t.Fatalf("member %d: %q uid=%d uname=%q mtime=%v", i, h.Name, h.Uid, h.Uname, h.ModTime)
		}
	}
	if err := VerifySnapshot(dst, key, names, sums); err != nil {
		t.Fatalf("the verifier refuses a good snapshot: %v", err)
	}
	out := filepath.Join(t.TempDir(), "opened")
	got, err := OpenSnapshot(dst, key, out)
	if err != nil || strings.Join(got, ",") != strings.Join(names, ",") {
		t.Fatalf("open: %v %v", got, err)
	}
	for _, n := range names {
		a, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(n)))
		b, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(n)))
		if err != nil || !bytes.Equal(a, b) {
			t.Fatalf("%s did not come back byte for byte: %v", n, err)
		}
	}
}

// THE ARTIFACT THAT IS KEPT IS THE ARTIFACT THAT WAS VERIFIED, and the one
// that is kept is the ciphertext: each of these is a file that would be
// published without the verifier, and none of them is the proved set.
func TestTheVerifierHoldsTheCiphertextToTheProvedSet(t *testing.T) {
	dir, names, sums := provedSet(t)
	key, recipient := snapshotKey(t)
	good := filepath.Join(t.TempDir(), "good"+SnapshotSuffix)
	if err := EncryptSnapshot(dir, names, recipient, good); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(good)
	write := func(b []byte) string {
		p := filepath.Join(t.TempDir(), "x"+SnapshotSuffix)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	flipped := bytes.Clone(raw)
	flipped[len(flipped)/2] ^= 0x01
	otherKey, _ := snapshotKey(t)
	wrongSums := map[string]string{}
	for k, v := range sums {
		wrongSums[k] = v
	}
	wrongSums["aii.db"] = strings.Repeat("0", 64)

	for name, tc := range map[string]struct {
		src   string
		key   []byte
		names []string
		sums  map[string]string
	}{
		"a flipped bit":              {write(flipped), key, names, sums},
		"cut short":                  {write(raw[:len(raw)-100]), key, names, sums},
		"cut at a chunk boundary":    {write(raw[:len(raw)/2]), key, names, sums},
		"another snapshot key":       {good, otherKey, names, sums},
		"a file that is not the one": {good, key, names, wrongSums},
		"a member the set lacks":     {good, key, names[:2], sums},
		"a member it should hold":    {good, key, append(append([]string{}, names...), "RECEIPT.json"), sums},
		"members out of order":       {good, key, []string{names[1], names[0], names[2]}, sums},
	} {
		if err := VerifySnapshot(tc.src, tc.key, tc.names, tc.sums); err == nil {
			t.Errorf("%s: THE VERIFIER PASSED IT", name)
		}
	}
	// EVERY BYTE OF THE CIPHERTEXT MUST AUTHENTICATE, not only the bytes
	// the archive reader happens to touch. This file is a whole, valid
	// archive of the proved set followed by more encrypted data, with one
	// bit flipped in that tail: the tar reader stops at the archive's end
	// and never reads it. Made with age and tar directly — ours never
	// writes one.
	{
		ownKey, ownRecipient := snapshotKey(t)
		rcpt, _ := age.ParseHybridRecipient(ownRecipient)
		var buf bytes.Buffer
		w, _ := age.Encrypt(&buf, rcpt)
		tw := tar.NewWriter(w)
		for _, n := range names {
			body, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(n)))
			tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg})
			tw.Write(body)
		}
		tw.Close()
		w.Write(bytes.Repeat([]byte{0}, 300<<10)) // well past one 64 KiB chunk
		w.Close()
		trailing := buf.Bytes()
		if err := VerifySnapshot(write(trailing), ownKey, names, sums); err != nil {
			t.Fatalf("fixture: the undamaged file with a tail does not verify: %v", err)
		}
		damaged := bytes.Clone(trailing)
		damaged[len(damaged)-1000] ^= 0x01
		if err := VerifySnapshot(write(damaged), ownKey, names, sums); err == nil {
			t.Error("a flipped bit past the archive's end: THE VERIFIER PASSED A CIPHERTEXT IT NEVER FINISHED READING")
		}
	}
	if err := VerifySnapshot(good, key, names, wrongSums); !errors.Is(err, ErrSnapshotMismatch) {
		t.Errorf("a mismatch is not named as one: %v", err)
	}
}

// AN ARCHIVE NEVER WRITES OUTSIDE THE DIRECTORY IT IS OPENED INTO, never
// over anything, and a refusal leaves nothing behind. The hostile archives
// are made with age and tar directly: ours never writes one.
func TestOpeningASnapshotNeverWritesOutsideItsDirectory(t *testing.T) {
	key, recipient := snapshotKey(t)
	r, _ := age.ParseHybridRecipient(recipient)
	hostile := func(h tar.Header, body string) string {
		var buf bytes.Buffer
		w, _ := age.Encrypt(&buf, r)
		tw := tar.NewWriter(w)
		h.Size = int64(len(body))
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		tw.WriteHeader(&h)
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(body))
		}
		tw.Close()
		w.Close()
		p := filepath.Join(t.TempDir(), "hostile"+SnapshotSuffix)
		os.WriteFile(p, buf.Bytes(), 0o600)
		return p
	}
	for name, h := range map[string]tar.Header{
		"climbs out":      {Name: "../escaped", Typeflag: tar.TypeReg, Mode: 0o600},
		"climbs out deep": {Name: "a/../../escaped", Typeflag: tar.TypeReg, Mode: 0o600},
		"absolute":        {Name: "/tmp/escaped-by-aii-test", Typeflag: tar.TypeReg, Mode: 0o600},
		"a link":          {Name: "aii.db", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		"a backslash":     {Name: `a\..\..\escaped`, Typeflag: tar.TypeReg, Mode: 0o600},
	} {
		parent := t.TempDir()
		out := filepath.Join(parent, "opened")
		if _, err := OpenSnapshot(hostile(h, "x"), key, out); err == nil {
			t.Errorf("%s: it opened", name)
		}
		if entries, _ := os.ReadDir(parent); len(entries) != 0 {
			t.Errorf("%s: a refused open left %v behind", name, entries)
		}
	}
	taken := t.TempDir()
	if _, err := OpenSnapshot(hostile(tar.Header{Name: "ok", Typeflag: tar.TypeReg, Mode: 0o600}, "x"), key, taken); err == nil {
		t.Error("a snapshot was unpacked over an existing directory")
	}
	if _, err := os.Stat(taken); err != nil {
		t.Error("the existing directory was removed by a refused open")
	}
}

func TestEncryptingNeverOverwritesAndLeavesNothingOnFailure(t *testing.T) {
	dir, names, _ := provedSet(t)
	_, recipient := snapshotKey(t)
	dst := filepath.Join(t.TempDir(), "taken"+SnapshotSuffix)
	os.WriteFile(dst, []byte("someone else's"), 0o600)
	if err := EncryptSnapshot(dir, names, recipient, dst); err == nil {
		t.Fatal("an existing file was written over")
	}
	if b, _ := os.ReadFile(dst); string(b) != "someone else's" {
		t.Fatal("the existing file was changed")
	}
	gone := filepath.Join(t.TempDir(), "gone"+SnapshotSuffix)
	if err := EncryptSnapshot(dir, append(names, "not-there"), recipient, gone); err == nil {
		t.Fatal("a missing member was not an error")
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatal("a failed encryption left a partial snapshot")
	}
	if err := EncryptSnapshot(dir, names, "age1notapostquantumrecipient", filepath.Join(t.TempDir(), "x")); err == nil {
		t.Fatal("a recipient that is not the post-quantum one was accepted")
	}
}

// sealTarStream encrypts raw plaintext — a tar stream built by hand — to a
// snapshot recipient, the way a hostile or merely careless writer could.
func sealTarStream(t *testing.T, recipient string, plaintext []byte) string {
	t.Helper()
	recipients, err := age.ParseRecipients(strings.NewReader(recipient + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w, err := age.Encrypt(&out, recipients...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plaintext); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "handmade"+SnapshotSuffix)
	if err := os.WriteFile(p, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func tarStream(t *testing.T, dir string, names []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, n := range names {
		body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(n)))
		if err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write(body)
	}
	tw.Close()
	return buf.Bytes()
}

func TestNothingFollowsASnapshotsArchive(t *testing.T) {
	dir, names, sums := provedSet(t)
	key, recipient := snapshotKey(t)
	proved := tarStream(t, dir, names)

	extraDir := t.TempDir()
	os.WriteFile(filepath.Join(extraDir, "unverified.txt"), []byte("a file no checksum list names"), 0o600)
	second := tarStream(t, extraDir, []string{"unverified.txt"})

	for name, plaintext := range map[string][]byte{
		"a second archive joined on":   append(append([]byte{}, proved...), second...),
		"a payload after the marker":   append(append([]byte{}, proved...), bytes.Repeat([]byte("payload "), 2000)...),
		"one stray byte after padding": append(append(append([]byte{}, proved...), make([]byte, 8192)...), 1),
	} {
		src := sealTarStream(t, recipient, plaintext)
		if err := VerifySnapshot(src, key, names, sums); err == nil {
			t.Errorf("%s: THE VERIFIER PASSED IT", name)
		}
		out := filepath.Join(t.TempDir(), "opened")
		if _, err := OpenSnapshot(src, key, out); err == nil {
			t.Errorf("%s: it OPENED", name)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("%s: a refused open left %s behind", name, out)
		}
	}
	// What a stock tar writes — the archive padded with zeros to its record
	// size — is the proved set and nothing else, and it verifies.
	padded := sealTarStream(t, recipient, append(append([]byte{}, proved...), make([]byte, 10240)...))
	if err := VerifySnapshot(padded, key, names, sums); err != nil {
		t.Fatalf("a zero-padded archive — what stock tar writes — did not verify: %v", err)
	}
}

// WHICH SNAPSHOT KEY OPENS A SNAPSHOT is asked of its header alone: the key
// it was made for opens it, any other does not, and nothing is decrypted to
// the disk to tell.
func TestSnapshotKeyOpensAsksTheHeaderAlone(t *testing.T) {
	dir, names, _ := provedSet(t)
	key, recipient := snapshotKey(t)
	other, _ := snapshotKey(t)
	dst := filepath.Join(t.TempDir(), "ledger-20260919T040000Z-seq2"+SnapshotSuffix)
	if err := EncryptSnapshot(dir, names, recipient, dst); err != nil {
		t.Fatal(err)
	}
	if err := SnapshotKeyOpens(dst, key); err != nil {
		t.Fatalf("the key a snapshot was made for does not open it: %v", err)
	}
	if err := SnapshotKeyOpens(dst, other); err == nil {
		t.Fatal("A SNAPSHOT KEY IT WAS NOT MADE FOR IS SAID TO OPEN IT")
	}
	if left, _ := os.ReadDir(filepath.Dir(dst)); len(left) != 1 {
		t.Fatalf("asking left something beside the snapshot: %v", left)
	}
}

// A ciphertext file is synced to disk before EncryptSnapshot returns, and a
// failing sync returns the error and removes the staging file so nothing
// unsynced can be renamed into place.
func TestEncryptSnapshotSyncsCiphertextBeforeReturnAndRemovesOnSyncFailure(t *testing.T) {
	dir, names, _ := provedSet(t)
	_, recipient := snapshotKey(t)

	good := filepath.Join(t.TempDir(), "synced"+SnapshotSuffix)
	var synced bool
	var syncedSize int64
	err := encryptSnapshotWithSync(dir, names, recipient, good, func(f *os.File) error {
		info, statErr := f.Stat()
		if statErr != nil {
			return statErr
		}
		synced = true
		syncedSize = info.Size()
		return f.Sync()
	})
	if err != nil {
		t.Fatalf("encryptSnapshotWithSync: %v", err)
	}
	if !synced || syncedSize == 0 {
		t.Fatalf("ciphertext sync was not invoked on flushed bytes: synced=%v size=%d", synced, syncedSize)
	}

	bad := filepath.Join(t.TempDir(), "sync-fail"+SnapshotSuffix)
	syncErr := errors.New("injected ciphertext sync failure")
	err = encryptSnapshotWithSync(dir, names, recipient, bad, func(*os.File) error {
		return syncErr
	})
	if !errors.Is(err, syncErr) {
		t.Fatalf("expected %v, got %v", syncErr, err)
	}
	if _, statErr := os.Stat(bad); !os.IsNotExist(statErr) {
		t.Fatalf("sync failure left staging ciphertext behind: %v", statErr)
	}
}

func TestInspectSnapshotListsMembersAndSumsWithoutWriting(t *testing.T) {
	dir, names, sums := provedSet(t)
	var list strings.Builder
	for _, n := range names {
		list.WriteString(sums[n] + "  " + n + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, SumsName), []byte(list.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	allNames := append(append([]string{}, names...), SumsName)
	key, recipient := snapshotKey(t)
	dst := filepath.Join(t.TempDir(), "ledger-20261120T110000Z-seq2"+SnapshotSuffix)
	if err := EncryptSnapshot(dir, allNames, recipient, dst); err != nil {
		t.Fatal(err)
	}

	summary, err := InspectSnapshot(dst, key)
	if err != nil {
		t.Fatalf("InspectSnapshot: %v", err)
	}
	if len(summary.Members) != len(allNames) {
		t.Fatalf("got %d members, want %d: %+v", len(summary.Members), len(allNames), summary.Members)
	}
	for i, wantName := range allNames {
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(wantName)))
		if err != nil {
			t.Fatal(err)
		}
		if summary.Members[i].Name != wantName || summary.Members[i].Size != fi.Size() {
			t.Fatalf("member %d = %+v, want {%s %d}", i, summary.Members[i], wantName, fi.Size())
		}
	}
	if summary.Signed {
		t.Fatalf("unsigned archive reported Signed=true")
	}
	if left, _ := os.ReadDir(filepath.Dir(dst)); len(left) != 1 {
		t.Fatalf("InspectSnapshot wrote files beside archive: %v", left)
	}

	signedSums := list.String() + strings.Repeat("a", 64) + "  " + SumsSigName + "\n"
	if err := os.WriteFile(filepath.Join(dir, SumsName), []byte(signedSums), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SumsSigName), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	signedDst := filepath.Join(t.TempDir(), "ledger-20261120T110001Z-seq2"+SnapshotSuffix)
	if err := EncryptSnapshot(dir, append(allNames, SumsSigName), recipient, signedDst); err != nil {
		t.Fatal(err)
	}
	signedSummary, err := InspectSnapshot(signedDst, key)
	if err != nil {
		t.Fatalf("InspectSnapshot(signed): %v", err)
	}
	if !signedSummary.Signed {
		t.Fatalf("signed archive reported Signed=false")
	}
}

func TestSumsStreamNamesSignatureMatchesSignedPartAcrossEdgeCasesAndOver16MiB(t *testing.T) {
	sigLine := strings.Repeat("0", 64) + "  " + SumsSigName + "\n"
	cases := []string{
		"",
		"\n",
		strings.Repeat("0", 64) + "  " + SumsSigName,
		sigLine,
		"  " + SumsSigName + "\n",
		"abc   " + SumsSigName + "\n",
		"abc  foo  " + SumsSigName + "\n",
		sigLine + "deadbeef  other.txt\n",
		"deadbeef  a.txt\n" + sigLine,
		"deadbeef  a.txt\n",
		strings.Repeat("a", 70000) + "  " + SumsSigName + "\n",
	}
	for i, tc := range cases {
		_, want := SignedPart([]byte(tc))
		for _, mode := range []struct {
			name string
			r    io.Reader
		}{
			{"whole", strings.NewReader(tc)},
			{"one-byte-chunks", iotest.OneByteReader(strings.NewReader(tc))},
			{"data-with-eof", iotest.DataErrReader(iotest.OneByteReader(strings.NewReader(tc)))},
		} {
			got, err := sumsStreamNamesSignature(mode.r)
			if err != nil {
				t.Fatalf("case %d (%s): %v", i, mode.name, err)
			}
			if got != want {
				t.Fatalf("case %d (%s): sumsStreamNamesSignature=%v, SignedPart=%v", i, mode.name, got, want)
			}
		}
	}

	line := strings.Repeat("b", 64) + "  witness-abandoned/0000000000000000000000000000000000000000000000000000000000000000.json\n"
	repeats := (17<<20)/len(line) + 1
	chunk := strings.Repeat(line, 1024)
	fullChunks := repeats / 1024
	readers := make([]io.Reader, 0, fullChunks+2)
	for i := 0; i < fullChunks; i++ {
		readers = append(readers, strings.NewReader(chunk))
	}
	gotUnsigned, err := sumsStreamNamesSignature(io.MultiReader(readers...))
	if err != nil || gotUnsigned {
		t.Fatalf("17 MiB unsigned stream: got=%v err=%v, want false", gotUnsigned, err)
	}
	readersSigned := make([]io.Reader, 0, fullChunks+1)
	for i := 0; i < fullChunks; i++ {
		readersSigned = append(readersSigned, strings.NewReader(chunk))
	}
	readersSigned = append(readersSigned, strings.NewReader(sigLine))
	gotSigned, err := sumsStreamNamesSignature(io.MultiReader(readersSigned...))
	if err != nil || !gotSigned {
		t.Fatalf("17 MiB signed stream: got=%v err=%v, want true", gotSigned, err)
	}
}

func TestOpenSnapshotClassifiesLocalWriteFailureAsLocalWriteError(t *testing.T) {
	dir, names, _ := provedSet(t)
	key, recipient := snapshotKey(t)
	dst := filepath.Join(t.TempDir(), "ledger-20261120T110000Z-seq2"+SnapshotSuffix)
	if err := EncryptSnapshot(dir, names, recipient, dst); err != nil {
		t.Fatal(err)
	}

	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := OpenSnapshot(dst, key, filepath.Join(blocker, "unpacked"))
	var writeErr *LocalWriteError
	if !errors.As(err, &writeErr) {
		t.Fatalf("local mkdir failure: got err=%v, want *LocalWriteError", err)
	}

	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xff
	corrupt := filepath.Join(t.TempDir(), "corrupt"+SnapshotSuffix)
	if err := os.WriteFile(corrupt, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = OpenSnapshot(corrupt, key, filepath.Join(t.TempDir(), "out"))
	if err == nil {
		t.Fatal("corrupted archive unexpectedly opened")
	}
	var corruptWriteErr *LocalWriteError
	if errors.As(err, &corruptWriteErr) {
		t.Fatalf("corrupted ciphertext falsely classified as *LocalWriteError: %v", err)
	}
}
