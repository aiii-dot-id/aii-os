//go:build acceptance

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type seedMember struct {
	name string
	kind byte
	data string
}

func makeTestSeed(t *testing.T, entries ...seedMember) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, m := range entries {
		h := &tar.Header{Name: m.name, Typeflag: m.kind, Mode: 0777, Size: int64(len(m.data))}
		if m.kind == tar.TypeSymlink || m.kind == tar.TypeLink {
			h.Linkname = "fixture"
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, m.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestOwnedSeedResetsEachAttempt(t *testing.T) {
	parent := t.TempDir()
	seed := makeTestSeed(t, seedMember{"./", tar.TypeDir, ""}, seedMember{"./data/", tar.TypeDir, ""}, seedMember{"data/fixture", tar.TypeReg, "original"})
	restore := func() string {
		t.Helper()
		slot, err := restoreOwnedSlot(t.Context(), parent, bytes.NewReader(seed), sha256.Sum256(seed))
		if err != nil {
			t.Fatal(err)
		}
		return slot
	}
	a := restore()
	check := func(slot, want string) {
		t.Helper()
		f := filepath.Join(slot, "data", "fixture")
		got, err := os.ReadFile(f)
		if err != nil || string(got) != want {
			t.Fatalf("read %q: %q, %v", f, got, err)
		}
		for p, mode := range map[string]os.FileMode{slot: 0700, filepath.Dir(f): 0700, f: 0600} {
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && st.Mode().Perm() != mode {
				t.Fatalf("mode of %s = %v", p, st.Mode().Perm())
			}
		}
	}
	check(a, "original")
	if err := os.WriteFile(filepath.Join(a, "data", "fixture"), []byte("first attempt"), 0600); err != nil {
		t.Fatal(err)
	}
	b := restore()
	if a == b {
		t.Fatal("reused slot")
	}
	check(a, "first attempt")
	check(b, "original")
}

func TestOwnedSeedRefusesIncompleteRestore(t *testing.T) {
	entry := seedMember{"data/fixture", tar.TypeReg, "original"}
	seed := makeTestSeed(t, entry)
	pin := sha256.Sum256(seed)
	cases := []struct {
		name   string
		raw    []byte
		reason string
	}{
		{"changed bytes", makeTestSeed(t, seedMember{"data/fixture", tar.TypeReg, "modified"}), "SHA-256"},
		{"duplicate alias", makeTestSeed(t, entry, seedMember{"./data/fixture", tar.TypeReg, "again"}), "repeated"},
		{"parent component", makeTestSeed(t, entry, seedMember{"data/../sibling", tar.TypeReg, "bad"}), "invalid"},
		{"absolute member", makeTestSeed(t, entry, seedMember{"/sibling", tar.TypeReg, "bad"}), "invalid"},
		{"link", makeTestSeed(t, entry, seedMember{"alias", tar.TypeSymlink, ""}), "neither"},
		{"hard link", makeTestSeed(t, entry, seedMember{"alias", tar.TypeLink, ""}), "neither"},
		{"special member", makeTestSeed(t, entry, seedMember{"pipe", tar.TypeFifo, ""}), "neither"},
		{"truncated payload", seed[:514], "unexpected EOF"},
		{"appended payload", append(bytes.Clone(seed), seed...), "after seed archive"},
		{"empty archive", makeTestSeed(t), "no regular files"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := sha256.Sum256(tc.raw)
			if tc.name == "changed bytes" {
				want = pin
			}
			parent := t.TempDir()
			slot, err := restoreOwnedSlot(t.Context(), parent, bytes.NewReader(tc.raw), want)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || slot != "" {
				t.Fatalf("slot %q, want refusal %q, got %v", slot, tc.reason, err)
			}
			items, err := os.ReadDir(parent)
			if err != nil || len(items) != 0 {
				t.Fatalf("partial restore: %v, %v", items, err)
			}
		})
	}
}

type cancelSeed struct {
	r          io.ReadSeeker
	cancel     context.CancelFunc
	cancelPass int
	rewinds    int
	cancelled  bool
	onCancel   func()
}

func (r *cancelSeed) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	target := r.cancelPass
	if target <= 0 {
		target = 1
	}
	if !r.cancelled && r.rewinds >= target {
		r.cancelled = true
		if r.onCancel != nil {
			r.onCancel()
		}
		r.cancel()
	}
	return n, err
}

func (r *cancelSeed) Seek(offset int64, whence int) (int64, error) {
	if offset == 0 && whence == io.SeekStart {
		r.rewinds++
	}
	return r.r.Seek(offset, whence)
}

func TestOwnedSeedCancellationCleansAttempt(t *testing.T) {
	parent := t.TempDir()
	seed := makeTestSeed(t, seedMember{"fixture", tar.TypeReg, "value"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sawSlotAtCancel := false
	cs := &cancelSeed{
		r:          bytes.NewReader(seed),
		cancel:     cancel,
		cancelPass: 2,
		onCancel: func() {
			items, err := os.ReadDir(parent)
			if err == nil && len(items) == 1 && strings.HasPrefix(items[0].Name(), "slot-") {
				sawSlotAtCancel = true
			}
		},
	}
	slot, err := restoreOwnedSlot(ctx, parent, cs, sha256.Sum256(seed))
	if !cs.cancelled || !sawSlotAtCancel {
		t.Fatalf("expected cancellation during unpack pass after slot creation (cancelled=%v sawSlotAtCancel=%v rewinds=%d)", cs.cancelled, sawSlotAtCancel, cs.rewinds)
	}
	if slot != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("slot=%q err=%v", slot, err)
	}
	items, err := os.ReadDir(parent)
	if err != nil || len(items) != 0 {
		t.Fatalf("partial slot: %v %v", items, err)
	}
}

func writeSeedFile(t *testing.T, data []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "seed.tar")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestPreparedOwnedTargetsReadIndependentStores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.db")
	db, err := store.NewForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InsertTurnMetric(store.TurnMetric{TsMs: 1, Source: "fixture", Calls: 17}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const cfg = `{"identity":{"db_path":"data/aii.db"},"dashboard":{"host":"127.0.0.1","port":8001,"require_token":true,"access_token":"fixture-only"}}`
	seed := makeTestSeed(t, seedMember{"config.json", tar.TypeReg, cfg}, seedMember{"data/aii.db", tar.TypeReg, string(body)})
	environ := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": t.TempDir(), liveIdentitiesEnv: t.TempDir()}
	file := writeSeedFile(t, seed)
	restore := func() target {
		t.Helper()
		s, e := prepareOwnedTarget(t.Context(), environ.get, file, sha256.Sum256(seed))
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	a, b := restore(), restore()
	if a.slotDir == b.slotDir {
		t.Fatal("shared slot")
	}
	observerA, err := a.openObserver()
	if err != nil {
		t.Fatal(err)
	}
	defer observerA.st.Close()
	observerB, err := b.openObserver()
	if err != nil {
		t.Fatal(err)
	}
	defer observerB.st.Close()
	writer, err := store.NewForTest(a.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.InsertTurnMetric(store.TurnMetric{TsMs: 2, Source: "fixture", Calls: 9}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		o    observer
		want int
	}{{observerA, 26}, {observerB, 17}} {
		var calls int
		if err := tc.o.st.DB().QueryRow("SELECT SUM(calls) FROM turn_metrics WHERE source='fixture'").Scan(&calls); err != nil || calls != tc.want {
			t.Fatalf("calls=%d want=%d err=%v", calls, tc.want, err)
		}
	}
}

func TestOwnedSeedParentAndConfigBoundaries(t *testing.T) {
	live := t.TempDir()
	parent := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(live, alias); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "other.db")
	if err := os.WriteFile(outside, []byte("other fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]any{"identity": map[string]any{"db_path": outside}, "dashboard": map[string]any{"host": "127.0.0.1", "port": 8001}})
	if err != nil {
		t.Fatal(err)
	}
	seed := makeTestSeed(t, seedMember{"config.json", tar.TypeReg, string(config)})
	for _, tc := range []struct {
		name, root, live, disposable, reason string
		unread                               bool
	}{
		{"undeclared", parent, live, "", needDisposable, true},
		{"missing protected root", parent, "", "1", needLiveNamed, true},
		{"live parent", live, live, "1", needNotLive, true},
		{"live alias", alias, live, "1", needNotLive, true},
		{"outside database", parent, live, "1", needAttemptDB, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := filepath.Join(t.TempDir(), "absent.tar")
			if !tc.unread {
				input = writeSeedFile(t, seed)
			}
			e := env{"AII_ROOT": tc.root, liveIdentitiesEnv: tc.live, "AII_ACCEPTANCE_DISPOSABLE": tc.disposable}
			got, err := prepareOwnedTarget(t.Context(), e.get, input, sha256.Sum256(seed))
			var r *refusal
			if !errors.As(err, &r) || r.requirement != tc.reason || got.slotDir != "" {
				t.Fatalf("target=%q err=%v", got.slotDir, err)
			}
			items, err := os.ReadDir(tc.root)
			if err != nil || len(items) != 0 {
				t.Fatalf("residue: %v %v", items, err)
			}
		})
	}
}

func TestDriveReadsMetricsFromTheFrozenSeedRestore(t *testing.T) {
	endpoint := newSlot(t, nil)
	config, err := os.ReadFile(filepath.Join(endpoint.dir, "config", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	seedDB := filepath.Join(t.TempDir(), "seed.db")
	db, err := store.NewForTest(seedDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(seedDB)
	if err != nil {
		t.Fatal(err)
	}
	seed := makeTestSeed(t, seedMember{"config/config.json", tar.TypeReg, string(config)}, seedMember{"data/aii.db", tar.TypeReg, string(body)})
	env := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": t.TempDir(), liveIdentitiesEnv: t.TempDir()}
	file := writeSeedFile(t, seed)
	for i := 1; i <= 2; i++ {
		tg, err := prepareOwnedTarget(t.Context(), env.get, file, sha256.Sum256(seed))
		if err != nil {
			t.Fatal(err)
		}
		writer, err := store.NewForTest(tg.dbPath)
		if err != nil {
			t.Fatal(err)
		}
		marker := int64(i * 11)
		endpoint.id.work = func(_ int) {
			if err := writer.InsertTurnMetric(store.TurnMetric{TsMs: time.Now().UnixMilli(), Source: "operator", Calls: int(marker)}); err != nil {
				t.Error(err)
			}
		}
		d := driver{target: tg, timeout: 2 * time.Second, poll: 10 * time.Millisecond, log: io.Discard}
		result, runErr := d.attempt(t.Context(), acceptance.Case{VariantID: "seed-readback", Input: "Record this fixture marker."})
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if runErr != nil {
			t.Fatal(runErr)
		}
		rows := result.Usage["turn_metrics"]
		if !result.Quiescent || len(rows) != 1 || rows[0]["calls"] != marker {
			t.Fatalf("attempt %d read %v; quiescent=%v", i, rows, result.Quiescent)
		}
	}
	if n := len(endpoint.id.said()); n != 2 {
		t.Fatalf("got %d fixture inputs, want two", n)
	}
}

func TestOwnedArchiveBoundary(t *testing.T) {
	parent, live := t.TempDir(), t.TempDir()
	cfg := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
	root := t.TempDir()
	link := filepath.Join(root, "alias")
	if err := os.Symlink(live, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(live, "resident.tar")
	if err := os.WriteFile(file, []byte("forbidden fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(root, "second-name.tar")
	if err := os.Link(file, hard); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(root, "seed-link.tar")
	if err := os.Symlink(file, sym); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, path, want string }{
		{"relative", "seed.tar", "absolute file path"}, {"directory", root, "regular file"},
		{"protected", file, needNotLive}, {"hard_link", hard, "one filesystem name"}, {"symlink_leaf", sym, "regular file"}, {"protected_parent_alias", filepath.Join(link, "resident.tar"), needNotLive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg, err := prepareOwnedTarget(t.Context(), cfg.get, tc.path, [sha256.Size]byte{})
			if err == nil || !strings.Contains(err.Error(), tc.want) || tg.slotDir != "" {
				t.Fatalf("target %q, err %v, want %q", tg.slotDir, err, tc.want)
			}
		})
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatalf("partial slot: %v %v", files, err)
	}
}

func TestOwnedArchivePathStillNamesTheOpenedFile(t *testing.T) {
	name := writeSeedFile(t, []byte("original"))
	seed, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	prior, err := seed.Stat()
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(filepath.Dir(name), "replacement")
	if err := os.WriteFile(replacement, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, name); err != nil {
		t.Fatal(err)
	}
	outside, err := checkLivePaths(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = admitOpenedSeed(name, prior, seed, outside); err == nil || !strings.Contains(err.Error(), "no longer names") {
		t.Fatalf("replaced path admitted or wrong error: %v", err)
	}
}
