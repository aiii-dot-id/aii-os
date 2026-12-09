package app

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func skelTone() []byte {
	const n = 4800
	pcm := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(math.Round(3000*math.Sin(2*math.Pi*440*float64(i)/16000)))))
	}
	return append(audio.WAVHeader(audio.Format{Rate: 16000, Channels: 1}, uint32(len(pcm))), pcm...)
}

func checkedEngineApp(t *testing.T, id, validation string, settled bool) *App {
	t.Helper()
	engine := sdkVoiceEngine(t)
	dir := t.TempDir()
	result := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name: "SessionChecks", KeyPath: filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db"),
	})
	result.Ledger.Close()
	root, status, err := packagetest.NewPlatformRelease("aiii_test_platform_release")
	if err != nil {
		t.Fatal(err)
	}
	rootRaw, _ := json.Marshal(root.Env)
	rootPath := filepath.Join(dir, "platform-root.json")
	if err := os.WriteFile(rootPath, rootRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	trust := filepath.Join(dir, "trust")
	if err := os.MkdirAll(trust, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trust, packagetest.StatusFilePlatform), status, 0o600); err != nil {
		t.Fatal(err)
	}
	pkg := voicePackageWith(t, dir, id, "0.1.0", engine, root, map[string][]byte{
		packagefmt.ValidationFile: []byte(validation),
		"checks/tone.wav":         skelTone(),
	})
	installPluginDir(t, dir, id, pkg)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	app := New(&Config{
		Identity: IdentityConfig{KeyPath: filepath.Join(dir, "identity.sec"),
			LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db")},
		LLM:        withTestProvider(t, dir, "test", "https://127.0.0.1:1", "m", "sk-x"),
		SourcePath: filepath.Join(dir, "config.json"),
		Dashboard:  DashboardConfig{Port: 0},
		Tools:      ToolsConfig{CWD: dir},
		Plugins:    PluginsConfig{Autoload: "T3", PlatformRoot: rootPath, WorkerBinary: exe},
		Agency:     defaultConfig().Agency,
	})
	start := startLiveForTest
	if !settled {
		start = func(a *App) error {
			_ = store.SeedForTest(a.configSnapshot().Identity.DBPath)
			return startLiveUnsettled(a)
		}
	}
	if err := start(app); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopApp(t, app) })
	return app
}

func instanceOf(a *App, id string) *pluginfacility.InstanceView {
	a.pluginMu.Lock()
	f := a.facility
	a.pluginMu.Unlock()
	if f == nil {
		return nil
	}
	for _, v := range f.Snapshot().Instances {
		if v.ID == id {
			return &v
		}
	}
	return nil
}

func heardOrTurned(t *testing.T, a *App, s string) int {
	t.Helper()
	n := len(historyRows(t, a, s))
	turns, _ := a.store.RecentTurns(50)
	for _, tr := range turns {
		if raw, _ := json.Marshal(tr); strings.Contains(string(raw), s) {
			n++
		}
	}
	return n
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func pluginStorageAliasName(id string) string {
	out := []byte(id)
	for i := 0; i < len(out); i++ {
		c := out[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			out[i] = '_'
		}
	}
	return string(out)
}

func verifiedHostOwnerID(nsDir, p string) (string, bool) {
	if filepath.Clean(filepath.Dir(p)) != nsDir {
		return "", false
	}
	name := filepath.Base(p)
	if !strings.HasSuffix(name, ".id") {
		return "", false
	}
	leaf := strings.TrimSuffix(name, ".id")
	if !isLowerHex64(leaf) {
		return "", false
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	leafInfo, err := os.Stat(filepath.Join(nsDir, leaf))
	if err != nil || !leafInfo.IsDir() {
		return "", false
	}
	raw, err := os.ReadFile(p)
	if err != nil || !strings.HasSuffix(string(raw), "\n") {
		return "", false
	}
	id := strings.TrimSuffix(string(raw), "\n")
	if !packagefmt.ValidManifestID(id) {
		return "", false
	}
	if pluginhost.PluginStorageLeaf(id) != leaf {
		return "", false
	}
	return id, true
}

func isHostStorageOwnerMarker(nsDir, p string) bool {
	_, ok := verifiedHostOwnerID(nsDir, p)
	return ok
}

func isHostCompatLeafAlias(baseClean, nsDir, p string) bool {
	if filepath.Clean(filepath.Dir(p)) != baseClean {
		return false
	}
	linkTarget, err := os.Readlink(p)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(linkTarget) {
		linkTarget = filepath.Join(baseClean, linkTarget)
	}
	linkTarget = filepath.Clean(linkTarget)
	leaf := filepath.Base(linkTarget)
	if !isLowerHex64(leaf) {
		return false
	}
	nsInfo, nsErr := os.Stat(nsDir)
	parentInfo, parentErr := os.Stat(filepath.Dir(linkTarget))
	if nsErr != nil || parentErr != nil || !os.SameFile(nsInfo, parentInfo) {
		return false
	}
	ownerID, ok := verifiedHostOwnerID(nsDir, filepath.Join(nsDir, leaf+".id"))
	if !ok {
		return false
	}
	canonInfo, cErr := os.Stat(filepath.Join(nsDir, leaf))
	targetInfo, tErr := os.Stat(linkTarget)
	if cErr != nil || tErr != nil || !os.SameFile(canonInfo, targetInfo) {
		return false
	}
	return filepath.Base(p) == pluginStorageAliasName(ownerID)
}

func isEntryLink(p string, d os.DirEntry) bool {
	if d.Type()&os.ModeSymlink != 0 {
		return true
	}
	if d.Type()&fs.ModeIrregular != 0 {
		_, err := os.Readlink(p)
		return err == nil
	}
	return false
}

func sameFileIn(visited []os.FileInfo, fi os.FileInfo) bool {
	for _, v := range visited {
		if os.SameFile(v, fi) {
			return true
		}
	}
	return false
}

func collectPrivateFiles(base string) ([]string, error) {
	if strings.TrimSpace(base) == "" {
		return nil, errors.New("private storage path is not configured")
	}
	baseClean := filepath.Clean(base)
	baseInfo, err := os.Lstat(baseClean)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !baseInfo.IsDir() || baseInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("private storage root %q is not a real directory (mode %v)", baseClean, baseInfo.Mode())
	}
	if _, rerr := os.Readlink(baseClean); rerr == nil {
		return nil, fmt.Errorf("private storage root %q is a link, not a real directory", baseClean)
	}
	nsDir := filepath.Join(baseClean, ".by-id")
	var visited []os.FileInfo
	var found []string

	var walk func(root string, direct bool) error
	walk = func(root string, direct bool) error {
		rfi, err := os.Stat(root)
		if err != nil {
			return err
		}
		if !rfi.IsDir() {
			found = append(found, root)
			return nil
		}
		if sameFileIn(visited, rfi) {
			return nil
		}
		visited = append(visited, rfi)

		return filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if p == root {
				return nil
			}
			if isEntryLink(p, d) {
				target, err := filepath.EvalSymlinks(p)
				if err != nil {
					return err
				}
				tfi, err := os.Stat(target)
				if err != nil {
					return err
				}
				if tfi.IsDir() {
					if !(direct && isHostCompatLeafAlias(baseClean, nsDir, p)) {
						found = append(found, p)
					}
					return walk(target, false)
				}
				found = append(found, p)
				return nil
			}
			if d.IsDir() {
				dfi, err := os.Stat(p)
				if err != nil {
					return err
				}
				if sameFileIn(visited, dfi) {
					return filepath.SkipDir
				}
				visited = append(visited, dfi)
				return nil
			}
			if d.Type().IsRegular() {
				if direct && isHostStorageOwnerMarker(nsDir, p) {
					return nil
				}
				found = append(found, p)
				return nil
			}
			found = append(found, p)
			return nil
		})
	}

	if err := walk(baseClean, true); err != nil {
		return nil, err
	}
	return found, nil
}

func privateFiles(t *testing.T, a *App) int {
	t.Helper()
	if a == nil || a.pluginOpts == nil || strings.TrimSpace(a.pluginOpts.PluginDataDir) == "" {
		t.Fatal("inspect private storage: PluginDataDir is not configured")
	}
	files, err := collectPrivateFiles(a.pluginOpts.PluginDataDir)
	if err != nil {
		t.Fatalf("inspect private storage: %v", err)
	}
	for _, p := range files {
		t.Logf("private storage holds %s", p)
	}
	return len(files)
}

func TestAnEngineWhoseSessionChecksPassServesAndWhatTheyHeardIsNoOnes(t *testing.T) {
	const id = "com.example.voice-skel"
	app := checkedEngineApp(t, id, `{"checks":[
		{"name":"hears its tail","sets":["*"],"lane":"session","input":{"audio":"checks/tone.wav"},"expect":{"events":{"order":["session_ready","transcript_final","input_finished"],"transcript_contains":["the tail, finalized"]}},"within_ms":10000},
		{"name":"speaks a sentence","sets":["*"],"lane":"session","input":{"text":"The local service is ready."},"expect":{"events":{"order":["session_ready","synthesis_start","synthesis_end"],"audio_at_least":{"ms":100,"rms_dbfs":-40}}},"within_ms":10000}]}`, true)
	voiceWait(t, "the engine serves after its checks", 30*time.Second, func() bool {
		ap := app.activePlugin(id)
		return ap != nil && ap.Voice.Load() != nil
	})
	inst := instanceOf(app, id)
	var verdict *pluginfacility.ChecksVerdict
	for _, a := range inst.Activations {
		if a.Role == pluginfacility.RoleActive {
			verdict = a.Checks
		}
	}
	if verdict == nil || verdict.State != pluginfacility.ChecksPassed {
		t.Fatalf("the card says its publisher's checks passed: %+v", verdict)
	}
	plane := app.AudioPlane()
	if err := plane.Register(&audio.Endpoint{ID: "spk", Label: "capture", Sink: audio.NewCaptureSink(mono16k)}); err != nil {
		t.Fatal(err)
	}

	vo, err := app.OpenVoiceSession(context.Background(), "", "spk", "output", nil)
	if err != nil {
		t.Fatalf("the operator's first open on the engine its checks ran on: %v", err)
	}
	if !strings.HasPrefix(vo.ID(), "vs-") {
		t.Fatalf("the operator's session is the application's: %q", vo.ID())
	}
	time.Sleep(500 * time.Millisecond)
	if n := heardOrTurned(t, app, "finalized"); n != 0 {
		t.Fatalf("a check's words reached %d heard records or turns", n)
	}
	if n := privateFiles(t, app); n != 0 {
		t.Fatalf("a check left %d files in the plugin's private storage", n)
	}
}

func TestASessionCheckThatFailsPassesTheSetOverWithItsWords(t *testing.T) {
	const id = "com.example.voice-skel"
	app := checkedEngineApp(t, id, `{"checks":[
		{"name":"hears cobalt lantern","sets":["*"],"lane":"session","input":{"audio":"checks/tone.wav"},"expect":{"events":{"transcript_contains":["cobalt lantern"]}},"within_ms":10000}]}`, false)
	var ref *pluginfacility.Refusal
	voiceWait(t, "the set refused at its checks", 30*time.Second, func() bool {
		if inst := instanceOf(app, id); inst != nil && inst.Refusal != nil {
			ref = inst.Refusal
			return true
		}
		return false
	})
	if ref.Stage != pluginfacility.StageValidation && !strings.Contains(ref.Error(), "its publisher's checks failed") {
		t.Fatalf("refused at its checks: %v", ref)
	}
	if !strings.Contains(refusalReason(ref)+selectionWords(instanceOf(app, id)), `"hears cobalt lantern": its transcript lacks "cobalt lantern"`) {
		t.Fatalf("the card says which check failed and how, in the publisher's words: %s %s", refusalReason(ref), selectionWords(instanceOf(app, id)))
	}
	if app.activePlugin(id) != nil {
		t.Fatal("a set whose checks failed for good must not serve")
	}
	if n := heardOrTurned(t, app, "finalized"); n != 0 {
		t.Fatalf("a check's words reached %d heard records or turns", n)
	}
}

func selectionWords(inst *pluginfacility.InstanceView) string {
	if inst == nil {
		return ""
	}
	var out []string
	for _, a := range inst.Activations {
		if a.Selection == nil {
			continue
		}
		for _, s := range a.Selection.Sets {
			for _, r := range s.Reasons {
				out = append(out, r.Words)
			}
		}
	}
	return strings.Join(out, " | ")
}

func TestVoicePrivateFilesSkipsOnlyHostOwnerMarkerAndCountsLeafAndNamespaceFiles(t *testing.T) {
	const id = "com.example.voice-skel"
	const prodAlias = "com_example_voice-skel"
	leaf := pluginhost.PluginStorageLeaf(id)

	setupBase := func(t *testing.T) (string, string, string) {
		t.Helper()
		base := t.TempDir()
		ns := filepath.Join(base, ".by-id")
		leafDir := filepath.Join(ns, leaf)
		if err := os.MkdirAll(leafDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ns, leaf+".id"), []byte(id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := atomicfile.LinkDir(leafDir, filepath.Join(base, prodAlias)); err != nil {
			t.Fatal(err)
		}
		return base, ns, leafDir
	}

	t.Run("unconfigured_storage_base_refused", func(t *testing.T) {
		for _, raw := range []string{"", "   "} {
			if files, err := collectPrivateFiles(raw); err == nil {
				t.Fatalf("collectPrivateFiles(%q) returned nil error (files=%v); expected unconfigured refusal", raw, files)
			}
		}
	})

	t.Run("alias_to_uppercase_hex_dir_counted", func(t *testing.T) {
		base := t.TempDir()
		ns := filepath.Join(base, ".by-id")
		canonDir := filepath.Join(ns, leaf)
		upperDir := filepath.Join(ns, strings.ToUpper(leaf))
		if err := os.MkdirAll(canonDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ns, leaf+".id"), []byte(id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(upperDir, 0o700); err != nil {
			t.Fatal(err)
		}
		ci, cerr := os.Stat(canonDir)
		ui, uerr := os.Stat(upperDir)
		if cerr == nil && uerr == nil && os.SameFile(ci, ui) {
			t.Skip("case-insensitive filesystem aliases uppercase and lowercase hex directories")
		}
		aliasPath := filepath.Join(base, prodAlias)
		if err := atomicfile.LinkDir(upperDir, aliasPath); err != nil {
			t.Fatal(err)
		}
		files, err := collectPrivateFiles(base)
		if err != nil {
			t.Fatalf("collectPrivateFiles unexpected error: %v", err)
		}
		if !slices.Contains(files, aliasPath) {
			t.Fatalf("collectPrivateFiles = %v; did not observe alias %q pointing to uppercase hex dir", files, aliasPath)
		}
	})

	t.Run("no_storage_dir_returns_empty", func(t *testing.T) {
		absent := filepath.Join(t.TempDir(), "not-created")
		files, err := collectPrivateFiles(absent)
		if err != nil {
			t.Fatalf("unexpected error for absent PluginDataDir: %v", err)
		}
		if len(files) != 0 {
			t.Fatalf("expected 0 files for absent PluginDataDir, got %v", files)
		}
		if got := privateFiles(t, &App{pluginOpts: &pluginhost.Options{PluginDataDir: absent}}); got != 0 {
			t.Fatalf("privateFiles returned %d for absent PluginDataDir", got)
		}
	})

	t.Run("linked_storage_base_refused", func(t *testing.T) {
		realBase, _, leafDir := setupBase(t)
		if err := os.WriteFile(filepath.Join(leafDir, "payload.bin"), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkedBase := filepath.Join(t.TempDir(), "linked-plugins-data")
		if err := atomicfile.LinkDir(realBase, linkedBase); err != nil {
			t.Fatal(err)
		}
		if files, err := collectPrivateFiles(linkedBase); err == nil {
			t.Fatalf("collectPrivateFiles accepted linked storage base %q and returned files=%v", linkedBase, files)
		}
	})

	t.Run("verified_host_owner_marker_only", func(t *testing.T) {
		base, _, _ := setupBase(t)
		files, err := collectPrivateFiles(base)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(files) != 0 {
			t.Fatalf("expected 0 files when only verified host owner marker and production alias exist, got %v", files)
		}
		if got := privateFiles(t, &App{pluginOpts: &pluginhost.Options{PluginDataDir: base}}); got != 0 {
			t.Fatalf("privateFiles counted %d files when only verified host owner marker and production alias exist", got)
		}
	})

	cases := []struct {
		name  string
		plant func(t *testing.T, base, ns, leafDir string) string
		extra func(t *testing.T, base, ns, leafDir, wantPath string)
	}{
		{
			name: "extra_alias_to_leaf_counted",
			plant: func(t *testing.T, base, _, leafDir string) string {
				p := filepath.Join(base, "extra_alias")
				if err := atomicfile.LinkDir(leafDir, p); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "unsanitized_dot_alias_to_leaf_counted",
			plant: func(t *testing.T, base, _, leafDir string) string {
				p := filepath.Join(base, id)
				if err := atomicfile.LinkDir(leafDir, p); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "payload_file_inside_leaf",
			plant: func(t *testing.T, _, _, leafDir string) string {
				p := filepath.Join(leafDir, "speaker.db")
				if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "dot_id_file_inside_leaf",
			plant: func(t *testing.T, _, _, leafDir string) string {
				p := filepath.Join(leafDir, "foo.id")
				if err := os.WriteFile(p, []byte(id+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "same_named_marker_file_inside_leaf",
			plant: func(t *testing.T, _, _, leafDir string) string {
				p := filepath.Join(leafDir, leaf+".id")
				if err := os.WriteFile(p, []byte(id+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "symlink_inside_leaf_to_host_marker",
			plant: func(t *testing.T, _, ns, leafDir string) string {
				p := filepath.Join(leafDir, "escape.id")
				if err := os.Symlink(filepath.Join(ns, leaf+".id"), p); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("Windows unprivileged file symlink unavailable: %v", err)
					}
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "directory_symlink_cycle_terminates_and_counts",
			plant: func(t *testing.T, base, _, leafDir string) string {
				p := filepath.Join(leafDir, "loop")
				if err := atomicfile.LinkDir(base, p); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "unexpected_file_in_by_id_namespace",
			plant: func(t *testing.T, _, ns, _ string) string {
				p := filepath.Join(ns, "rogue.txt")
				if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "non_hex_dot_id_file_in_by_id_namespace",
			plant: func(t *testing.T, _, ns, _ string) string {
				p := filepath.Join(ns, "rogue.id")
				if err := os.WriteFile(p, []byte(id+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "uppercase_hex_dot_id_in_by_id_namespace",
			plant: func(t *testing.T, _, ns, _ string) string {
				otherID := "com.example.upper"
				otherLeaf := pluginhost.PluginStorageLeaf(otherID)
				if err := os.MkdirAll(filepath.Join(ns, otherLeaf), 0o700); err != nil {
					t.Fatal(err)
				}
				p := filepath.Join(ns, strings.ToUpper(otherLeaf)+".id")
				if err := os.WriteFile(p, []byte(otherID+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "hex_dot_id_without_sibling_leaf_dir",
			plant: func(t *testing.T, _, ns, _ string) string {
				otherID := "com.example.other"
				otherLeaf := pluginhost.PluginStorageLeaf(otherID)
				p := filepath.Join(ns, otherLeaf+".id")
				if err := os.WriteFile(p, []byte(otherID+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "hex_dot_id_with_regular_file_sibling",
			plant: func(t *testing.T, _, ns, _ string) string {
				otherID := "com.example.filesib"
				otherLeaf := pluginhost.PluginStorageLeaf(otherID)
				if err := os.WriteFile(filepath.Join(ns, otherLeaf), []byte("not-a-dir"), 0o600); err != nil {
					t.Fatal(err)
				}
				p := filepath.Join(ns, otherLeaf+".id")
				if err := os.WriteFile(p, []byte(otherID+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
			extra: func(t *testing.T, _, ns, _, markerPath string) {
				if isHostStorageOwnerMarker(ns, markerPath) {
					t.Fatalf("isHostStorageOwnerMarker(%q) returned true when sibling leaf is a regular file", markerPath)
				}
			},
		},
		{
			name: "hex_dot_id_with_mismatched_content",
			plant: func(t *testing.T, _, ns, _ string) string {
				otherLeaf := pluginhost.PluginStorageLeaf("com.example.other")
				if err := os.MkdirAll(filepath.Join(ns, otherLeaf), 0o700); err != nil {
					t.Fatal(err)
				}
				p := filepath.Join(ns, otherLeaf+".id")
				if err := os.WriteFile(p, []byte(id+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "hex_dot_id_with_trailing_payload",
			plant: func(t *testing.T, _, ns, _ string) string {
				p := filepath.Join(ns, leaf+".id")
				if err := os.WriteFile(p, []byte(id+"\nextra\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
		{
			name: "stray_file_in_storage_root",
			plant: func(t *testing.T, base, _, _ string) string {
				p := filepath.Join(base, leaf+".id")
				if err := os.WriteFile(p, []byte(id+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return p
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, ns, leafDir := setupBase(t)
			wantPath := tc.plant(t, base, ns, leafDir)
			if tc.extra != nil {
				tc.extra(t, base, ns, leafDir, wantPath)
			}
			files, err := collectPrivateFiles(base)
			if err != nil {
				t.Fatalf("collectPrivateFiles unexpected error for %s: %v", tc.name, err)
			}
			if !slices.Contains(files, wantPath) {
				t.Fatalf("collectPrivateFiles(%s) = %v; did not observe planted path %q", tc.name, files, wantPath)
			}
		})
	}

	t.Run("broken_symlink_refused", func(t *testing.T) {
		base, _, leafDir := setupBase(t)
		dangling := filepath.Join(leafDir, "dangling")
		missing := filepath.Join(leafDir, "does-not-exist")
		if err := os.Symlink(missing, dangling); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("Windows unprivileged file symlink unavailable: %v", err)
			}
			t.Fatal(err)
		}
		if files, err := collectPrivateFiles(base); err == nil {
			t.Fatalf("collectPrivateFiles ignored broken symlink and returned files=%v", files)
		}
	})

	t.Run("unreadable_subtree_refused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory mode bits do not block owner reads on Windows")
		}
		if os.Geteuid() == 0 {
			t.Skip("root bypasses POSIX 0000 directory read permission; exercised under unprivileged uid")
		}
		base, _, leafDir := setupBase(t)
		secretDir := filepath.Join(leafDir, "locked")
		if err := os.MkdirAll(secretDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secretDir, "hidden.bin"), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(secretDir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(secretDir, 0o700) })
		if files, err := collectPrivateFiles(base); err == nil {
			t.Fatalf("collectPrivateFiles ignored unreadable subtree and returned files=%v", files)
		}
	})
}
