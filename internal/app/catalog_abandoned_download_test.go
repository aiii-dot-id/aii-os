package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/filelock"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
)

const (
	abandonedDownloadChildEnv = "AII_APP_ABANDONED_DOWNLOAD_CHILD"
	abandonedDownloadURLEnv   = "AII_APP_ABANDONED_DOWNLOAD_URL"
	abandonedDownloadSHAEnv   = "AII_APP_ABANDONED_DOWNLOAD_SHA"
	abandonedDownloadSizeEnv  = "AII_APP_ABANDONED_DOWNLOAD_SIZE"
	abandonedDownloadID       = "org.example.abandoned"
)

func abandonedDownloadIndex(url, sha string, size int64) plugincatalog.Index {
	return plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: abandonedDownloadID, Version: "1.0.0", Tier: "T1", Summary: "stalls",
			Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: url, SHA256: sha, Size: size}}}}}
}

func stalledPackageServer(t *testing.T, body []byte) (url, sha string, size int64, release func()) {
	t.Helper()
	sum := sha256.Sum256(body)
	cut := 4096
	if cut >= len(body) {
		cut = len(body) / 2
	}
	released := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(released) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body[:cut])
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-released:
		}
		_, _ = w.Write(body[cut:])
	}))
	t.Cleanup(func() { release(); srv.Close() })
	return srv.URL, "sha256:" + hex.EncodeToString(sum[:]), int64(len(body)), release
}

func stagedGlob(dir string) []string {
	ours, _ := filepath.Glob(filepath.Join(dir, "plugins", ".fetch-*"))
	legacy, _ := filepath.Glob(filepath.Join(dir, "plugins", ".download-*"))
	return append(ours, legacy...)
}

func downloadFiles(dir string) []string {
	m := stagedGlob(dir)
	var out []string
	for _, p := range m {
		if !strings.HasSuffix(p, ".lock") {
			out = append(out, p)
		}
	}
	return out
}

func stagingLeftovers(dir string) []string {
	return stagedGlob(dir)
}

func responderPackage(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(buildResponderVer(t, dir, abandonedDownloadID, "1.0.0", ""))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func downloadingChild(t *testing.T, dir string, body []byte) (*ownedChild, func()) {
	t.Helper()
	url, sha, size, release := stalledPackageServer(t, body)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "-test.run=^TestADownloadAStopAbandonedIsRemovedAtBootAndAnotherIdentitysIsNot$", "-test.count=1")
	child.Env = append(os.Environ(), abandonedDownloadChildEnv+"="+dir, abandonedDownloadURLEnv+"="+url,
		abandonedDownloadSHAEnv+"="+sha, abandonedDownloadSizeEnv+"="+strconv.FormatInt(size, 10))
	logPath := filepath.Join(t.TempDir(), "child.log")
	out, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	child.Stdout, child.Stderr = out, out

	owned, err := startOwnedChild(t, child)
	if err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		if m := downloadFiles(dir); len(m) == 1 {
			if st, err := os.Stat(m[0]); err == nil && st.Size() > 0 {
				return owned, release
			}
		}
		if time.Now().After(deadline) {
			raw, _ := os.ReadFile(logPath)
			t.Fatalf("the child's download never arrived beside the slots in %s:\n%s", dir, raw)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func finishes(t *testing.T, child *ownedChild, dir string) {
	t.Helper()
	ended, err := child.wait(90 * time.Second)
	if !ended {
		t.Fatal("the download in flight never finished once its server was released")
	}
	if err != nil {
		t.Fatalf("the download in flight did not go on to install: %v", err)
	}
	if pkgs, _ := filepath.Glob(filepath.Join(dir, "plugins", abandonedDownloadID, "*.aiiospkg")); len(pkgs) != 1 {
		t.Fatalf("the finished install placed no package: %v", pkgs)
	}
	if left := stagingLeftovers(dir); len(left) != 0 {
		t.Fatalf("the finished install left its download beside the slots: %v", left)
	}
}

func TestADownloadAStopAbandonedIsRemovedAtBootAndAnotherIdentitysIsNot(t *testing.T) {
	if dir := os.Getenv(abandonedDownloadChildEnv); dir != "" {
		size, _ := strconv.ParseInt(os.Getenv(abandonedDownloadSizeEnv), 10, 64)
		t.Chdir(dir)
		app := startCatalogApp(t, dir, abandonedDownloadIndex(os.Getenv(abandonedDownloadURLEnv), os.Getenv(abandonedDownloadSHAEnv), size))
		app.pkgFetch = loopbackFetcher()
		if err := app.InstallFromCatalog(context.Background(), abandonedDownloadID); err != nil {
			os.Exit(4)
		}
		os.Exit(0)
	}
	a, b := catalogInstallDir(t), catalogInstallDir(t)

	childA, _ := downloadingChild(t, a, make([]byte, 1<<20))
	if childA.exited() {
		t.Fatalf("identity A's child ended before it was stopped: %v", childA.err)
	}
	childA.stop()
	if abandoned := downloadFiles(a); len(abandoned) != 1 {
		t.Fatalf("the killed child left no download to find: %v", abandoned)
	}

	childB, releaseB := downloadingChild(t, b, responderPackage(t, b))
	inFlight := downloadFiles(b)
	before, err := os.ReadFile(inFlight[0])
	if err != nil {
		t.Fatal(err)
	}

	url, sha, size, _ := stalledPackageServer(t, make([]byte, 1<<20))
	t.Chdir(a)
	startCatalogApp(t, a, abandonedDownloadIndex(url, sha, size))

	if left := downloadFiles(a); len(left) != 0 {
		t.Fatalf("the download a stop abandoned is still beside the slots after boot: %v", left)
	}
	if left := stagingLeftovers(a); len(left) != 0 {
		t.Fatalf("the abandoned download's owner record is still beside the slots after boot: %v", left)
	}
	if childB.exited() {
		t.Fatalf("identity B's download ended during A's boot: %v", childB.err)
	}
	after, err := os.ReadFile(inFlight[0])
	if err != nil {
		t.Fatalf("identity B's download in flight was removed by A's boot: %v", err)
	}
	if len(after) < len(before) {
		t.Fatalf("identity B's download in flight shrank during A's boot: %d to %d bytes", len(before), len(after))
	}
	releaseB()
	finishes(t, childB, b)
}

func TestACollectionInASharedStagingDirectoryKeepsAnotherProcesssDownload(t *testing.T) {
	dir := catalogInstallDir(t)
	child, release := downloadingChild(t, dir, responderPackage(t, dir))
	live := stagingLeftovers(dir)
	if len(live) != 2 {
		t.Fatalf("a download in flight is its data file and its owner record: %v", live)
	}
	t.Chdir(dir)
	collectAbandonedDownloads()
	for _, p := range live {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("a collection in the shared directory removed %s of the other process's live download: %v", filepath.Base(p), err)
		}
	}
	release()
	finishes(t, child, dir)
}

func installOne(t *testing.T, dir string) (*App, error) {
	t.Helper()
	body := responderPackage(t, dir)
	url, sha := servePackage(t, body)
	t.Chdir(dir)
	app := startCatalogApp(t, dir, abandonedDownloadIndex(url, sha, int64(len(body))))
	app.pkgFetch = loopbackFetcher()
	return app, app.InstallFromCatalog(context.Background(), abandonedDownloadID)
}

func setSeam[T any](t *testing.T, p *T, v T) {
	t.Helper()
	prev := *p
	*p = v
	t.Cleanup(func() { *p = prev })
}

func TestACollectionBetweenTheFetchAndThePlacingKeepsTheInstall(t *testing.T) {
	dir := catalogInstallDir(t)
	ran := false
	setSeam(t, &installStep, func(step string) {
		if step == "fetched" {
			collectAbandonedDownloads()
			ran = true
		}
	})
	if _, err := installOne(t, dir); err != nil {
		t.Fatalf("an install with a collection between its fetch and its placing failed: %v", err)
	}
	if !ran {
		t.Fatal("the collection did not run between the fetch and the placing")
	}
	if pkgs, _ := filepath.Glob(filepath.Join(dir, "plugins", abandonedDownloadID, "*.aiiospkg")); len(pkgs) != 1 {
		t.Fatalf("the install placed no package: %v", pkgs)
	}
	if left := stagingLeftovers(dir); len(left) != 0 {
		t.Fatalf("the install left its download beside the slots: %v", left)
	}
}

func TestACollectionWaitsWhileADownloadIsBeingStarted(t *testing.T) {
	dir := catalogInstallDir(t)
	done := make(chan struct{})
	var early bool
	setSeam(t, &sidecarMade, func(string) {
		go func() { collectAbandonedDownloads(); close(done) }()
		select {
		case <-done:
			early = true
		case <-time.After(300 * time.Millisecond):
		}
	})
	if _, err := installOne(t, dir); err != nil {
		t.Fatalf("an install with a collection asked for while its download was starting failed: %v", err)
	}
	if early {
		t.Fatal("a collection ran while a download's owner record existed unlocked")
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the collection never ran once the download had started")
	}
	if left := stagingLeftovers(dir); len(left) != 0 {
		t.Fatalf("the install left its download beside the slots: %v", left)
	}
}

func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	root := filepath.Join(dir, "plugins")
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == stagingLockName {
			return nil
		}
		raw, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		out[rel] = string(raw)
		return nil
	})
	return out
}

func treeNames(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func settledTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	t.Chdir(dir)
	app := startCatalogApp(t, dir, plugincatalog.Index{Version: 1})
	last, since := treeOf(t, dir), time.Now()
	deadline := time.Now().Add(30 * time.Second)
	for time.Since(since) < 2*time.Second {
		if time.Now().After(deadline) {
			t.Fatalf("the plugins tree in %s never settled: %v", dir, treeNames(last))
		}
		time.Sleep(100 * time.Millisecond)
		if now := treeOf(t, dir); !sameTree(now, last) {
			last, since = now, time.Now()
		}
	}
	stopApp(t, app)
	return treeOf(t, dir)
}

func sameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func writeStaged(t *testing.T, p string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, body, 0o640); err != nil {
		t.Fatal(err)
	}
}

func TestAKeptReleaseEndsABootAsItWouldWithNoAbandonedDownload(t *testing.T) {
	const id = "org.example.kept"
	twins := []string{catalogInstallDir(t), catalogInstallDir(t)}
	for _, dir := range twins {
		writeStaged(t, filepath.Join(dir, keptPath(id, id+"-1.aiiospkg")), []byte("the release that served"))
		writeStaged(t, filepath.Join(dir, "plugins", id, id+"-2.aiiospkg"), []byte("the update"))
	}
	writeStaged(t, filepath.Join(twins[1], "plugins", ".fetch-77.lock"), []byte(ownsMark))
	writeStaged(t, filepath.Join(twins[1], "plugins", ".fetch-77"), []byte("half a download"))

	plain, withAbandoned := settledTree(t, twins[0]), settledTree(t, twins[1])
	if !sameTree(plain, withAbandoned) {
		t.Fatalf("the boot that collected an abandoned download ended with another tree than an ordinary one:\nordinary: %v\nwith it:  %v", treeNames(plain), treeNames(withAbandoned))
	}
}

func TestADownloadWithNoOwnerRecordIsKeptAndSaid(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeStaged(t, filepath.Join("plugins", ".download-1234"), []byte("an earlier release's download"))
	logs := logsink.CaptureForTest(t)
	collectAbandonedDownloads()
	if _, err := os.Lstat(filepath.Join("plugins", ".download-1234")); err != nil {
		t.Fatalf("a download with no owner record was removed: %v", err)
	}
	if !logs.Contains("kept .download-1234 beside the slots (29 bytes)") {
		t.Fatalf("the kept download is not said:\n%s", logs.String())
	}
}

func TestAnOwnerRecordWhoseLockCannotBeAskedKeepsItsDownload(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeStaged(t, filepath.Join("plugins", ".fetch-55.lock"), nil)
	writeStaged(t, filepath.Join("plugins", ".fetch-55"), []byte("a download"))
	setSeam(t, &lockSidecar, func(*os.File) error { return errors.New("planted lock failure") })
	logs := logsink.CaptureForTest(t)
	collectAbandonedDownloads()
	for _, p := range []string{".fetch-55.lock", ".fetch-55"} {
		if _, err := os.Lstat(filepath.Join("plugins", p)); err != nil {
			t.Fatalf("%s went when its lock could not be asked: %v", p, err)
		}
	}
	if !logs.Contains("could not be asked") {
		t.Fatalf("the unknown owner is not said:\n%s", logs.String())
	}
}

func TestAPlacedInstallWhoseRecordCannotBeRetiredIsSaidAndCollectedLater(t *testing.T) {
	dir := catalogInstallDir(t)
	setSeam(t, &stagingWait, 200*time.Millisecond)
	var hold *os.File
	setSeam(t, &installStep, func(step string) {
		if step != "placed" {
			return
		}
		f, err := os.OpenFile(filepath.Join("plugins", stagingLockName), os.O_RDWR|os.O_CREATE, 0o640)
		if err != nil {
			t.Error(err)
			return
		}
		if err := filelock.Lock(f); err != nil {
			t.Error(err)
		}
		hold = f
	})
	logs := logsink.CaptureForTest(t)
	if _, err := installOne(t, dir); err != nil {
		t.Fatalf("a placed install whose record could not be retired answers as installed: %v", err)
	}
	if !logs.Contains("is installed; its download's owner record") {
		t.Fatalf("what is left of the download is not said in the operator's log:\n%s", logs.String())
	}
	if pkgs, _ := filepath.Glob(filepath.Join(dir, "plugins", abandonedDownloadID, "*.aiiospkg")); len(pkgs) != 1 {
		t.Fatalf("the placed package is not in its slot: %v", pkgs)
	}
	left := stagingLeftovers(dir)
	if len(left) != 1 || !strings.HasSuffix(left[0], ".lock") {
		t.Fatalf("only the owner record stays when it cannot be retired: %v", left)
	}
	hold.Close()
	collectAbandonedDownloads()
	if left := stagingLeftovers(dir); len(left) != 0 {
		t.Fatalf("the next collection did not take the record left behind: %v", left)
	}
}

func TestACollectionWithNothingStagedMakesNothing(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("plugins", 0o750); err != nil {
		t.Fatal(err)
	}
	collectAbandonedDownloads()
	if entries, _ := os.ReadDir("plugins"); len(entries) != 0 {
		t.Fatalf("a collection with nothing staged left %v", entries)
	}
}

func TestARefusedDownloadThatCannotBeRemovedKeepsItsOwnerRecord(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("plugins", 0o750); err != nil {
		t.Fatal(err)
	}
	d, data, err := beginDownload()
	if err != nil {
		t.Fatal(err)
	}
	data.Close()

	if err := d.retire(); err == nil || !strings.Contains(err.Error(), "owner record is kept") {
		t.Fatalf("retiring a download whose data remains must keep its record and say so: %v", err)
	}
	if _, err := os.Lstat(d.data + downloadLockSuffix); err != nil {
		t.Fatalf("the owner record went while its data remained: %v", err)
	}
	logs := logsink.CaptureForTest(t)
	collectAbandonedDownloads()
	if left := stagingLeftovers(dir); len(left) != 0 {
		t.Fatalf("the boot after did not collect the download it owned: %v", left)
	}
	if logs.Contains("no owner record") {
		t.Fatalf("this release's download was taken for an earlier release's:\n%s", logs.String())
	}
}

func TestAnEarlierReleasesDownloadIsNeverNamedByAnOwnerRecord(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeStaged(t, filepath.Join("plugins", ".download-4242"), []byte("0.2.2's download"))
	d, data, err := beginDownload()
	if err != nil {
		t.Fatal(err)
	}
	data.Close()
	if !strings.HasPrefix(filepath.Base(d.data), ".fetch-") || !strings.HasPrefix(filepath.Base(d.lock.Name()), ".fetch-") {
		t.Fatalf("this release's download is not in its own name space: %s, %s", d.data, d.lock.Name())
	}
	_ = os.Remove(d.data)
	if err := d.retire(); err != nil {
		t.Fatal(err)
	}
	collectAbandonedDownloads()
	if _, err := os.Lstat(filepath.Join("plugins", ".download-4242")); err != nil {
		t.Fatalf("an earlier release's download was removed: %v", err)
	}
}

const interruptedStartChildEnv = "AII_APP_INTERRUPTED_START_CHILD"

func TestAStopBetweenANewRecordAndItsDataKeepsARecordlessDownload(t *testing.T) {
	const taken, free = ".fetch-0000000000000000", ".fetch-1111111111111111"
	if dir := os.Getenv(interruptedStartChildEnv); dir != "" {
		t.Chdir(dir)
		names := []string{taken, free}
		downloadName = func() (string, error) {
			n := names[0]
			if len(names) > 1 {
				names = names[1:]
			}
			return n, nil
		}
		sidecarMade = func(string) {
			_ = os.WriteFile(filepath.Join(dir, "record-made"), nil, 0o600)
			select {}
		}
		_, _, _ = beginDownload()
		os.Exit(3)
	}
	dir := t.TempDir()
	recordless := filepath.Join(dir, "plugins", taken)
	writeStaged(t, recordless, []byte("a download left with no record"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "-test.run=^TestAStopBetweenANewRecordAndItsDataKeepsARecordlessDownload$", "-test.count=1")
	child.Env = append(os.Environ(), interruptedStartChildEnv+"="+dir)
	owned, err := startOwnedChild(t, child)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		if _, err := os.Lstat(filepath.Join(dir, "record-made")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the child never reached the step between its record and its data")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Lstat(recordless + downloadLockSuffix); err == nil {
		t.Fatal("a record was made for a name whose data already existed")
	}
	if _, err := os.Lstat(filepath.Join(dir, "plugins", free+downloadLockSuffix)); err != nil {
		t.Fatalf("the child was not stopped after making the free name's record: %v", err)
	}
	if owned.exited() {
		t.Fatalf("the child ended before it was stopped: %v", owned.err)
	}
	owned.stop()

	t.Chdir(dir)
	logs := logsink.CaptureForTest(t)
	collectAbandonedDownloads()
	raw, err := os.ReadFile(recordless)
	if err != nil || string(raw) != "a download left with no record" {
		t.Fatalf("the recordless download of this form did not survive the boot after: %q %v", raw, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "plugins", free+downloadLockSuffix)); err == nil {
		t.Fatal("the interrupted start's lone record was not collected")
	}
	if !logs.Contains("kept " + taken) {
		t.Fatalf("the recordless download is not said:\n%s", logs.String())
	}
}

func TestADataNameThatAppearsAfterItsRecordTakesTheRecordWithIt(t *testing.T) {
	const raced, free = ".fetch-2222222222222222", ".fetch-3333333333333333"
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("plugins", 0o750); err != nil {
		t.Fatal(err)
	}
	names := []string{raced, free}
	setSeam(t, &downloadName, func() (string, error) {
		n := names[0]
		if len(names) > 1 {
			names = names[1:]
		}
		return n, nil
	})
	appeared := filepath.Join("plugins", raced)
	setSeam(t, &sidecarMade, func(data string) {
		if data == appeared {
			writeStaged(t, data, []byte("appeared between the look and the create"))
		}
	})
	d, data, err := beginDownload()
	if err != nil {
		t.Fatalf("a start whose first name turned out taken did not go on under a free one: %v", err)
	}
	data.Close()
	if filepath.Base(d.data) != free {
		t.Fatalf("the start took %s, not the free name %s", d.data, free)
	}
	if _, err := os.Lstat(appeared + downloadLockSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the record made for a name that turned out taken outlived the start: %v", err)
	}
	raw, err := os.ReadFile(appeared)
	if err != nil || string(raw) != "appeared between the look and the create" {
		t.Fatalf("the file that appeared was touched: %q %v", raw, err)
	}
	_ = os.Remove(d.data)
	if err := d.retire(); err != nil {
		t.Fatal(err)
	}
}

func TestARecordThatCannotBeRemovedAfterACollisionClaimsNothing(t *testing.T) {
	const raced, free = ".fetch-4444444444444444", ".fetch-5555555555555555"
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("plugins", 0o750); err != nil {
		t.Fatal(err)
	}
	names := []string{raced, free}
	setSeam(t, &downloadName, func() (string, error) {
		n := names[0]
		if len(names) > 1 {
			names = names[1:]
		}
		return n, nil
	})
	appeared := filepath.Join("plugins", raced)
	setSeam(t, &sidecarMade, func(data string) {
		if data == appeared {
			writeStaged(t, data, []byte("not this release's to take"))
		}
	})
	setSeam(t, &removeRecord, func(p string) error {
		if p == appeared+downloadLockSuffix {
			return errors.New("planted removal failure")
		}
		return os.Remove(p)
	})
	d, data, err := beginDownload()
	if err != nil {
		t.Fatalf("the start did not go on under a free name: %v", err)
	}
	data.Close()
	if _, err := os.Lstat(appeared + downloadLockSuffix); err != nil {
		t.Fatalf("the planted failure did not leave the record on disk: %v", err)
	}
	_ = os.Remove(d.data)
	if err := d.retire(); err != nil {
		t.Fatal(err)
	}
	collectAbandonedDownloads()
	raw, err := os.ReadFile(appeared)
	if err != nil || string(raw) != "not this release's to take" {
		t.Fatalf("a record that never claimed its file let a collection take it: %q %v", raw, err)
	}
}

func TestAStartWhoseClaimCannotBeWrittenDoesNotStart(t *testing.T) {
	for _, step := range []string{"write", "sync"} {
		t.Run(step, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.Mkdir("plugins", 0o750); err != nil {
				t.Fatal(err)
			}
			setSeam(t, &markRecord, func(*os.File) error { return errors.New("planted " + step + " failure") })
			if _, _, err := beginDownload(); err == nil || !strings.Contains(err.Error(), "planted "+step) {
				t.Fatalf("a start whose claim's %s failed went ahead: %v", step, err)
			}
			if left := stagingLeftovers(dir); len(left) != 0 {
				t.Fatalf("a refused start left %v", left)
			}
		})
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("plugins", 0o750); err != nil {
		t.Fatal(err)
	}
	d, data, err := beginDownload()
	if err != nil {
		t.Fatal(err)
	}
	data.Close()
	raw, err := os.ReadFile(d.lock.Name())
	if err != nil || string(raw) != ownsMark {
		t.Fatalf("a started download's record does not claim it: %q %v", raw, err)
	}
	_ = os.Remove(d.data)
	if err := d.retire(); err != nil {
		t.Fatal(err)
	}
}

func TestARecordThatCannotBeReadKeepsBothFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeStaged(t, filepath.Join("plugins", ".fetch-66.lock"), []byte(ownsMark))
	writeStaged(t, filepath.Join("plugins", ".fetch-66"), []byte("an owned download"))
	setSeam(t, &readMark, func(*os.File) (bool, error) { return false, errors.New("planted read failure") })
	logs := logsink.CaptureForTest(t)
	collectAbandonedDownloads()
	for _, p := range []string{".fetch-66.lock", ".fetch-66"} {
		if _, err := os.Lstat(filepath.Join("plugins", p)); err != nil {
			t.Fatalf("%s went when its record could not be read: %v", p, err)
		}
	}
	if !logs.Contains("could not be read") {
		t.Fatalf("the unread record is not said:\n%s", logs.String())
	}
}

type fakeRecord struct {
	writeErr, syncErr error
	short             bool
	wrote             []byte
	synced            bool
}

func (f *fakeRecord) WriteAt(b []byte, _ int64) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if f.short {
		return len(b) - 1, nil
	}
	f.wrote = append([]byte(nil), b...)
	return len(b), nil
}

func (f *fakeRecord) Sync() error {
	if f.syncErr != nil {
		return f.syncErr
	}
	f.synced = true
	return nil
}

func TestWritingAClaimReturnsAFailedWriteAndAFailedSyncApart(t *testing.T) {
	if err := writeClaim(&fakeRecord{writeErr: errors.New("write refused")}); err == nil || err.Error() != "write refused" {
		t.Fatalf("a failed write is not returned: %v", err)
	}
	f := &fakeRecord{syncErr: errors.New("sync refused")}
	if err := writeClaim(f); err == nil || err.Error() != "sync refused" {
		t.Fatalf("a failed sync after a good write is not returned: %v", err)
	}
	if err := writeClaim(&fakeRecord{short: true}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("a short write is not returned: %v", err)
	}
	ok := &fakeRecord{}
	if err := writeClaim(ok); err != nil || string(ok.wrote) != ownsMark || !ok.synced {
		t.Fatalf("a good claim is not written and synced: %v %q %v", err, ok.wrote, ok.synced)
	}
}

type errReaderAt struct {
	src string
	n   int
	err error
}

func (r errReaderAt) ReadAt(b []byte, _ int64) (int, error) {
	return copy(b, r.src[:r.n]), r.err
}

func TestReadingAClaimTellsAShortRecordFromAFailedRead(t *testing.T) {
	cases := []struct {
		name   string
		r      io.ReaderAt
		owning bool
		fails  bool
	}{
		{"owning", strings.NewReader(ownsMark), true, false},
		{"empty, read to its end", strings.NewReader(""), false, false},
		{"short, read to its end", strings.NewReader("ow"), false, false},
		{"other bytes", strings.NewReader("xxxxx"), false, false},
		{"read fails at once", errReaderAt{"", 0, errors.New("device error")}, false, true},
		{"read fails part way", errReaderAt{"ow", 2, errors.New("device error")}, false, true},
	}
	for _, c := range cases {
		owning, err := readClaim(c.r)
		if owning != c.owning || (err != nil) != c.fails {
			t.Errorf("%s: owning %v, error %v; want owning %v, failing %v", c.name, owning, err, c.owning, c.fails)
		}
	}
}

func TestARefusedStartWhoseDataCannotBeRemovedSaysBoth(t *testing.T) {
	for _, c := range []struct {
		name    string
		mark    func(*os.File) error
		removed bool
		said    string
	}{
		{"provisional", func(*os.File) error { return errors.New("planted claim failure") }, false, "never claimed it"},
		{"claim written, sync failed", func(f *os.File) error {
			if _, err := f.WriteAt([]byte(ownsMark), 0); err != nil {
				return err
			}
			return errors.New("planted claim failure")
		}, true, "a stop interrupted before it was installed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.Mkdir("plugins", 0o750); err != nil {
				t.Fatal(err)
			}
			setSeam(t, &markRecord, c.mark)
			setSeam(t, &removeData, func(string) error { return errors.New("planted removal failure") })
			_, _, err := beginDownload()
			if err == nil || !strings.Contains(err.Error(), "planted claim failure") || !strings.Contains(err.Error(), "could not be removed") {
				t.Fatalf("a refused start whose data stayed does not say both: %v", err)
			}
			if strings.Contains(err.Error(), "stays for a later start") {
				t.Fatalf("the refusal promises an outcome the next boot decides: %v", err)
			}
			if left := downloadFiles(dir); len(left) != 1 {
				t.Fatalf("the data that could not be removed is not there: %v", left)
			}
			setSeam(t, &removeData, os.Remove)
			logs := logsink.CaptureForTest(t)
			collectAbandonedDownloads()
			if left := downloadFiles(dir); (len(left) == 0) != c.removed {
				t.Fatalf("the boot after left %v (removed wanted: %v)", left, c.removed)
			}
			if !logs.Contains(c.said) {
				t.Fatalf("the boot after does not say what it did (%q):\n%s", c.said, logs.String())
			}
		})
	}
}

type ownedChild struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func startOwnedChild(t testing.TB, cmd *exec.Cmd) (*ownedChild, error) {
	t.Helper()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &ownedChild{cmd: cmd, done: make(chan struct{})}
	go func() {
		c.err = cmd.Wait()
		close(c.done)
	}()
	t.Cleanup(c.stop)
	return c, nil
}

func (c *ownedChild) exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *ownedChild) wait(d time.Duration) (bool, error) {
	select {
	case <-c.done:
		return true, c.err
	case <-time.After(d):
		return false, nil
	}
}

func (c *ownedChild) stop() {
	if !c.exited() {
		_ = c.cmd.Process.Kill()
	}
	<-c.done
}

const ownedChildSleeperEnv = "AII_TEST_OWNED_CHILD_SLEEPER"

func TestAnOwnedChildIsWaitedForOnce(t *testing.T) {
	if os.Getenv(ownedChildSleeperEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestAnOwnedChildIsWaitedForOnce$", "-test.count=1")
	cmd.Env = append(os.Environ(), ownedChildSleeperEnv+"=1")
	c, err := startOwnedChild(t, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if ended, _ := c.wait(50 * time.Millisecond); ended {
		t.Fatalf("the sleeping child ended at once: %v", c.err)
	}
	stopped := make(chan struct{})
	go func() { c.stop(); c.stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("stopping the child did not return")
	}
	if c.err == nil || cmd.ProcessState == nil || cmd.ProcessState.Success() {
		t.Fatalf("the stopped child was not waited for by its one wait: err=%v state=%v", c.err, cmd.ProcessState)
	}
	if ended, err := c.wait(time.Second); !ended || err != c.err {
		t.Fatalf("a wait after the stop did not give the one wait's answer: %v %v", err, ended)
	}
}
