package dashboard

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func tlsFolderEntries(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range ents {
		if TLSDirLockName != "" && e.Name() == TLSDirLockName {
			continue
		}
		if !e.Type().IsRegular() {
			out[e.Name()] = []byte("<" + e.Type().String() + ">")
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = b
	}
	return out
}

func assertTLSFolderAsFound(t *testing.T, dir string, before map[string][]byte, replaceErr error) {
	t.Helper()
	after := tlsFolderEntries(t, dir)
	var added, gone []string
	for n := range after {
		if _, ok := before[n]; !ok {
			added = append(added, n)
		}
	}
	for n, b := range before {
		if got, ok := after[n]; !ok || !bytes.Equal(got, b) {
			gone = append(gone, n)
		}
	}
	sort.Strings(added)
	sort.Strings(gone)
	if len(added) != 0 || len(gone) != 0 {
		t.Fatalf("the failed replace did not leave the TLS folder as it found it: added %v, changed or removed %v (%v)", added, gone, replaceErr)
	}
}

func TestAFailedReplaceThatPutsTheRootBackLeavesNoArchive(t *testing.T) {
	faults := map[string]func(string, string, []byte, os.FileMode) error{
		"key_published_not_durable":  failingRootWrite("EC PRIVATE KEY", writePublishedNotDurable),
		"cert_not_published":         failingRootWrite("CERTIFICATE", certRefused),
		"cert_published_not_durable": failingRootWrite("CERTIFICATE", writePublishedNotDurable),
	}
	for label, fault := range faults {
		for _, keyThere := range []bool{true, false} {
			name := label + "/key_there"
			if !keyThere {
				name = label + "/key_absent"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				seedLegacy022RootAndLoopbackLeaf(t, dir)
				if !keyThere {
					if err := os.Remove(filepath.Join(dir, "dashboard-ca.key")); err != nil {
						t.Fatal(err)
					}
				}
				pair := readRootPair(t, dir)
				before := tlsFolderEntries(t, dir)
				standIn(t, &writeRootPEM, fault)
				_, err := ReplaceCA(dir)
				assertFailedReplaceLeftTheRootItFound(t, dir, pair, keyThere, err)
				assertTLSFolderAsFound(t, dir, before, err)
			})
		}
	}
}

func TestAFailedReplaceKeepsItsArchiveWhenTheRootIsNotBack(t *testing.T) {
	dir := t.TempDir()
	seedLegacy022RootAndLoopbackLeaf(t, dir)
	certPath := filepath.Join(dir, "dashboard-ca.crt")
	pair := readRootPair(t, dir)
	before := asideFiles(t, certPath)
	_ = replaceLeavingAMismatch(t, dir)
	assertOneMoreAside(t, certPath, before, pair.cert)
}

func TestTheArchiveOfAFailedReplaceIsRemovedOnlyAsSaid(t *testing.T) {
	run := func(t *testing.T, fault func(string, string, []byte, os.FileMode) error) (string, map[string][]byte, rootPairFiles, error) {
		t.Helper()
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		pair := readRootPair(t, dir)
		before := asideFiles(t, filepath.Join(dir, "dashboard-ca.crt"))
		standIn(t, &writeRootPEM, fault)
		_, err := ReplaceCA(dir)
		assertFailedReplaceLeftTheRootItFound(t, dir, pair, true, err)
		assertTheReplacesOwnErrorIsFirst(t, err)
		return dir, before, pair, err
	}
	certFault := failingRootWrite("CERTIFICATE", certRefused)

	says := func(t *testing.T, err error, want, not []string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Fatalf("the failure does not say %q: %v", w, err)
			}
		}
		for _, n := range not {
			if strings.Contains(err.Error(), n) {
				t.Fatalf("the failure says %q, which was not seen: %v", n, err)
			}
		}
	}
	const (
		saidLeft      = "was left where it is, because"
		saidUnchecked = "this replace did not remove the copy of the old root certificate at "
		saidWhy       = "and could not check whether it is still there or what it holds: "
		saidRefused   = "could not be removed: "
		saidRemoved   = "was removed, but the folder "
	)

	t.Run("removal_refused_keeps_it_and_says_so", func(t *testing.T) {
		standIn(t, &archiveRemove, func(string) error { return errors.New("remove refused: stood-in") })
		dir, before, pair, err := run(t, certFault)
		says(t, err, []string{saidRefused, "remove refused: stood-in"}, []string{saidLeft, saidUnchecked, saidRemoved})
		assertOneMoreAside(t, filepath.Join(dir, "dashboard-ca.crt"), before, pair.cert)
	})

	t.Run("sync_refused_says_the_removal_may_not_last", func(t *testing.T) {
		standIn(t, &archiveSyncDir, func(string) error { return errors.New("sync refused: stood-in") })
		dir, before, _, err := run(t, certFault)
		says(t, err, []string{saidRemoved, " could not be synced, so the removal may not survive a crash: sync refused: stood-in"}, []string{saidLeft, saidUnchecked, saidRefused})
		if after := asideFiles(t, filepath.Join(dir, "dashboard-ca.crt")); len(after) != len(before) {
			t.Fatalf("the archive is still there although its removal was said: %d before, %d after", len(before), len(after))
		}
	})

	t.Run("a_write_back_error_keeps_it", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		pair := readRootPair(t, dir)
		certPath := filepath.Join(dir, "dashboard-ca.crt")
		before := asideFiles(t, certPath)
		standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", writePublishedNotDurable))
		standIn(t, &rootRestoreWrite, func(path string, data []byte, mode os.FileMode) (bool, error) {
			if published, err := atomicfile.WriteReplace(path, data, mode); err != nil {
				return published, err
			}
			return true, errors.New("put back published but not durable: stood-in")
		})
		_, err := ReplaceCA(dir)
		if err == nil || !strings.Contains(err.Error(), "in place again, but writing it back reported an error") {
			t.Fatalf("the failure does not say the write-back reported an error: %v", err)
		}
		assertTheReplacesOwnErrorIsFirst(t, err)
		if after := readRootPair(t, dir); !bytes.Equal(after.cert, pair.cert) || !bytes.Equal(after.key, pair.key) {
			t.Fatal("the pair found is not back")
		}
		assertOneMoreAside(t, certPath, before, pair.cert)
	})

	duringTheCertWrite := func(do func(archive string) error) func(string, string, []byte, os.FileMode) error {
		return func(path, bt string, der []byte, mode os.FileMode) error {
			if bt != "CERTIFICATE" {
				return writePEM(path, bt, der, mode)
			}
			names, _ := filepath.Glob(path + ".replaced-*")
			if len(names) != 1 {
				return errors.New("expected exactly one archive during the certificate write")
			}
			if err := do(names[0]); err != nil {
				return err
			}
			return errStoodIn
		}
	}

	t.Run("an_archive_that_changed_is_left_and_said", func(t *testing.T) {
		changed := []byte("not the archived certificate\n")
		dir, _, _, err := run(t, duringTheCertWrite(func(archive string) error { return os.WriteFile(archive, changed, 0o644) }))
		says(t, err, []string{saidLeft + " it no longer holds the certificate this replace archived"}, []string{saidUnchecked, saidRefused, saidRemoved})
		after := asideFiles(t, filepath.Join(dir, "dashboard-ca.crt"))
		if len(after) != 1 {
			t.Fatalf("expected the changed archive to stay, found %d", len(after))
		}
		for _, b := range after {
			if !bytes.Equal(b, changed) {
				t.Fatal("the changed archive was rewritten")
			}
		}
	})

	t.Run("an_archive_that_is_no_longer_a_plain_file_is_left_and_said", func(t *testing.T) {
		var at string
		dir, _, _, err := run(t, duringTheCertWrite(func(archive string) error {
			at = archive
			if err := os.Remove(archive); err != nil {
				return err
			}
			return os.Mkdir(archive, 0o700)
		}))
		says(t, err, []string{saidLeft + " it is no longer the plain file this replace wrote"}, []string{saidUnchecked, saidRefused, saidRemoved})
		if info, lerr := os.Lstat(at); lerr != nil || !info.IsDir() || filepath.Dir(at) != dir {
			t.Fatalf("the folder standing at the archive's name was not left where it is: %v", lerr)
		}
	})

	t.Run("a_missing_archive_is_said_as_not_checked", func(t *testing.T) {
		dir, before, _, err := run(t, duringTheCertWrite(os.Remove))
		says(t, err, []string{saidUnchecked, saidWhy}, []string{saidLeft, saidRefused, saidRemoved, "was kept"})
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the failure does not carry what the look at the archive answered: %v", err)
		}
		if after := asideFiles(t, filepath.Join(dir, "dashboard-ca.crt")); len(after) != len(before) {
			t.Fatalf("an archive is there although it was removed under the replace: %d before, %d after", len(before), len(after))
		}
	})

	t.Run("an_archive_that_cannot_be_read_is_said_as_not_checked", func(t *testing.T) {
		standIn(t, &archiveReadBack, func(path string) ([]byte, error) {
			return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
		})
		dir, before, pair, err := run(t, certFault)
		says(t, err, []string{saidUnchecked, saidWhy}, []string{saidLeft, saidRefused, saidRemoved, "was kept"})
		if !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("the failure does not carry what the read of the archive answered: %v", err)
		}
		assertOneMoreAside(t, filepath.Join(dir, "dashboard-ca.crt"), before, pair.cert)
	})
}

func assertTheReplacesOwnErrorIsFirst(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.HasPrefix(err.Error(), "mint replacement local root: ") {
		t.Fatalf("the replace's own failure is not said first: %v", err)
	}
}

func TestTheArchiveOfAFailedReplaceGoesOnlyAfterThePairIsReadBack(t *testing.T) {
	for _, keyThere := range []bool{true, false} {
		name := "key_there"
		if !keyThere {
			name = "key_absent"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			seedLegacy022RootAndLoopbackLeaf(t, dir)
			certPath := filepath.Join(dir, "dashboard-ca.crt")
			if !keyThere {
				if err := os.Remove(filepath.Join(dir, "dashboard-ca.key")); err != nil {
					t.Fatal(err)
				}
			}
			pair := readRootPair(t, dir)
			standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", writePublishedNotDurable))
			readBacks, readBacksWithoutArchive := 0, 0
			standIn(t, &rootReadBack, func(path string) ([]byte, error) {
				readBacks++
				if names, _ := filepath.Glob(certPath + ".replaced-*"); len(names) != 1 {
					readBacksWithoutArchive++
				}
				return os.ReadFile(path)
			})
			removals := 0
			standIn(t, &archiveRemove, func(path string) error {
				removals++
				now := readRootPair(t, dir)
				if !bytes.Equal(now.cert, pair.cert) || now.keyThere != pair.keyThere || !bytes.Equal(now.key, pair.key) {
					t.Errorf("the archive is being removed while the pair found is not in place")
				}
				return os.Remove(path)
			})
			_, err := ReplaceCA(dir)
			assertFailedReplaceLeftTheRootItFound(t, dir, pair, keyThere, err)
			assertTheReplacesOwnErrorIsFirst(t, err)
			if readBacks < 2 || readBacksWithoutArchive != 0 {
				t.Fatalf("of %d reads of the pair, %d were made with the archive already gone", readBacks, readBacksWithoutArchive)
			}
			if removals != 1 {
				t.Fatalf("the archive's removal was made %d times, want once", removals)
			}
			if after := asideFiles(t, certPath); len(after) != 0 {
				t.Fatalf("the archive is still there: %d", len(after))
			}
		})
	}
}

func TestTheRootIsPutBackByAtomicfilesOwnPublish(t *testing.T) {
	if reflect.ValueOf(rootRestoreWrite).Pointer() != reflect.ValueOf(putBackRootFile).Pointer() {
		t.Fatal("restoreRootPair no longer puts the root back by atomicfile.WriteReplace")
	}
}

func TestAnArchiveWrittenWithAnErrorIsTakenAwayAgain(t *testing.T) {
	for _, keyThere := range []bool{true, false} {
		name := "key_there"
		if !keyThere {
			name = "key_absent"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			seedLegacy022RootAndLoopbackLeaf(t, dir)
			if !keyThere {
				if err := os.Remove(filepath.Join(dir, "dashboard-ca.key")); err != nil {
					t.Fatal(err)
				}
			}
			before := tlsFolderEntries(t, dir)
			notDurable := errors.New("stand-in: the folder could not be synced")
			var wrote []string
			standIn(t, &archiveWriteNew, func(path string, data []byte, perm os.FileMode) (bool, error) {
				published, err := atomicfile.WriteNew(path, data, perm)
				if err != nil || !published {
					t.Fatalf("premise: the stand-in's real write of %s did not publish: published=%v err=%v", path, published, err)
				}
				wrote = append(wrote, path)
				return true, notDurable
			})
			_, err := ReplaceCA(dir)
			if len(wrote) != 1 {
				t.Fatalf("premise: the archive write ran %d times, want once", len(wrote))
			}
			if err == nil {
				t.Fatal("the replace reported success although writing the archive reported an error")
			}
			if !errors.Is(err, notDurable) || !strings.HasPrefix(err.Error(), "archive existing root cert: ") {
				t.Fatalf("the replace's error does not name the archive phase and its cause first: %v", err)
			}
			if _, serr := os.Lstat(wrote[0]); !errors.Is(serr, fs.ErrNotExist) {
				t.Fatalf("the archive %s written with an error is still there (lstat: %v); replace said: %v", wrote[0], serr, err)
			}
			assertTLSFolderAsFound(t, dir, before, err)
		})
	}
}

func TestAnArchiveNameTakenWithATemporaryLeftStopsTheReplace(t *testing.T) {
	dir := t.TempDir()
	seedLegacy022RootAndLoopbackLeaf(t, dir)
	pair := readRootPair(t, dir)
	before := tlsFolderEntries(t, dir)
	leftover := filepath.Join(dir, "stood-in-temporary")
	refused := errors.New("stand-in: removal refused")
	calls := 0
	standIn(t, &archiveWriteNew, func(path string, data []byte, perm os.FileMode) (bool, error) {
		calls++
		if calls > 1 {
			return atomicfile.WriteNew(path, data, perm)
		}
		if err := os.WriteFile(leftover, data, 0o600); err != nil {
			t.Fatalf("premise: the stand-in could not leave its temporary: %v", err)
		}
		return false, errors.Join(
			&fs.PathError{Op: "link", Path: path, Err: fs.ErrExist},
			&atomicfile.LeftoverError{Path: leftover, Err: &fs.PathError{Op: "remove", Path: leftover, Err: refused}},
		)
	})

	_, err := ReplaceCA(dir)
	if err == nil {
		t.Fatalf("the replace reported success although a temporary file was left at %s (the archive write ran %d times)", leftover, calls)
	}
	if calls != 1 {
		t.Fatalf("the archive write ran %d times, want once: the replace went on to another name", calls)
	}
	var left *atomicfile.LeftoverError
	if !errors.As(err, &left) || left.Path != leftover || !errors.Is(err, refused) {
		t.Fatalf("the failure does not carry the temporary left and why: %v", err)
	}
	if !errors.Is(err, fs.ErrExist) || !strings.HasPrefix(err.Error(), "archive existing root cert: ") || !strings.Contains(err.Error(), leftover) {
		t.Fatalf("the failure does not name the archive phase, the collision and the path still there: %v", err)
	}
	if after := readRootPair(t, dir); !bytes.Equal(after.cert, pair.cert) || !bytes.Equal(after.key, pair.key) {
		t.Fatal("the root was touched")
	}
	if err := os.Remove(leftover); err != nil {
		t.Fatalf("premise: the stood-in temporary is not where it was left: %v", err)
	}
	assertTLSFolderAsFound(t, dir, before, err)
}

func TestAnArchiveNameAlreadyTakenIsTriedUnderTheNext(t *testing.T) {
	dir := t.TempDir()
	seedLegacy022RootAndLoopbackLeaf(t, dir)
	pair := readRootPair(t, dir)
	certPath := filepath.Join(dir, "dashboard-ca.crt")
	taken := []byte("taken in the moment before the archive was written\n")
	var tried []string
	standIn(t, &archiveWriteNew, func(path string, data []byte, perm os.FileMode) (bool, error) {
		tried = append(tried, path)
		if len(tried) == 1 {
			if err := os.WriteFile(path, taken, 0o644); err != nil {
				t.Fatalf("premise: the name could not be taken: %v", err)
			}
		}
		published, err := atomicfile.WriteNew(path, data, perm)
		if len(tried) == 1 {
			var left *atomicfile.LeftoverError
			if published || !errors.Is(err, fs.ErrExist) || errors.As(err, &left) {
				t.Fatalf("premise: the write onto the taken name did not answer a collision alone: published=%v err=%v", published, err)
			}
		}
		return published, err
	})

	if _, err := ReplaceCA(dir); err != nil {
		t.Fatalf("a replace whose first archive name was taken failed: %v", err)
	}
	if len(tried) != 2 || tried[1] != tried[0]+".1" {
		t.Fatalf("the archive write was tried at %q, want the taken name and then the next", tried)
	}
	asides := asideFiles(t, certPath)
	if len(asides) != 2 {
		t.Fatalf("%d files beside the certificate, want the taken one and the archive", len(asides))
	}
	if got, _ := os.ReadFile(tried[0]); !bytes.Equal(got, taken) {
		t.Fatal("the file at the taken name was changed")
	}
	if got, _ := os.ReadFile(tried[1]); !bytes.Equal(got, pair.cert) {
		t.Fatal("the archive under the next name does not hold the certificate found")
	}
}
