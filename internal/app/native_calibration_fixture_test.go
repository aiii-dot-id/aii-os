//go:build !android && !ios

package app

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

const (
	nativeCalibrationFixtureID   = "id.example.calibration-fixture"
	nativeCalibrationInterfaceID = "id.example.calibration_fixture.core"
)

type nativeCalibrationFixture struct {
	archive string
	store   *store.Store
	reg     *tools.Registry
	opts    *pluginhost.Options
	active  *pluginhost.ActivePlugin
	app     *App
}

func buildNativeCalibrationFixture(t *testing.T, sdkDir, dir string) string {
	t.Helper()
	pinBytes, err := os.ReadFile("../../test/sdk-compat.rev")
	if err != nil {
		t.Fatalf("read test/sdk-compat.rev: %v", err)
	}
	pin := strings.TrimSpace(string(pinBytes))
	buildDir, err := resolvePinnedSDKDir(sdkDir, pin, dir)
	if err != nil {
		t.Fatal(err)
	}
	source, err := filepath.Abs("testdata/native-calibration/main.go")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "calibration-fixture")
	build := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", binary, source)
	build.Dir = buildDir
	build.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the native calibration fixture: %v\n%s", err, out)
	}
	return binary
}

func gitReadOnlyCmdCtx(ctx context.Context, sdkDir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", sdkDir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

func gitReadOnlyCmd(sdkDir string, args ...string) *exec.Cmd {
	return gitReadOnlyCmdCtx(context.Background(), sdkDir, args...)
}

func resolvePinnedSDKDir(sdkDir, pin, workDir string) (string, error) {
	if pin == "" {
		return "", errors.New("native calibration fixture needs a non-empty SDK commit SHA in test/sdk-compat.rev")
	}
	headOut, headErr := gitReadOnlyCmd(sdkDir, "rev-parse", "HEAD").CombinedOutput()
	head := strings.TrimSpace(string(headOut))
	if headErr == nil && head == pin {
		porcelain, stErr := gitReadOnlyCmd(sdkDir, "status", "--porcelain").CombinedOutput()
		if stErr != nil {
			return "", fmt.Errorf("native calibration fixture could not inspect git status of AII_PLUGIN_SDK_DIR=%s at commit %s: %v (%s)",
				sdkDir, pin, stErr, strings.TrimSpace(string(porcelain)))
		}
		if len(porcelain) != 0 {
			return "", fmt.Errorf("native calibration fixture needs a clean SDK checkout at AII_PLUGIN_SDK_DIR=%s (HEAD=%s has uncommitted changes: %s)",
				sdkDir, pin, strings.TrimSpace(string(porcelain)))
		}
		return sdkDir, nil
	}
	catOut, catErr := gitReadOnlyCmd(sdkDir, "cat-file", "-e", pin+"^{commit}").CombinedOutput()
	if catErr != nil {
		headDetail := fmt.Sprintf("HEAD=%s", head)
		if headErr != nil {
			headDetail = fmt.Sprintf("rev-parse HEAD failed: %v (%s)", headErr, head)
		}
		return "", fmt.Errorf("native calibration fixture needs pinned SDK commit %s (from test/sdk-compat.rev) in AII_PLUGIN_SDK_DIR=%s (%s; git cat-file -e %s^{commit}: %v; %s)",
			pin, sdkDir, headDetail, pin, catErr, strings.TrimSpace(string(catOut)))
	}
	dest := filepath.Join(workDir, "sdk-pin")
	if err := extractPinnedSDKTree(sdkDir, pin, dest); err != nil {
		return "", fmt.Errorf("native calibration fixture could not extract pinned SDK commit %s from AII_PLUGIN_SDK_DIR=%s into %s: %w",
			pin, sdkDir, dest, err)
	}
	return dest, nil
}

func extractPinnedSDKTree(sdkDir, pin, dest string) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cmd := gitReadOnlyCmdCtx(ctx, sdkDir, "-c", "core.autocrlf=false", "-c", "core.eol=lf", "archive", "--format=tar", pin)
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	extractErr := untarContained(stdout, dest)
	if extractErr != nil {
		cancel()
		_ = stdout.Close()
		_ = cmd.Wait()
		return extractErr
	}

	_, drainErr := io.Copy(io.Discard, stdout)
	if waitErr := cmd.Wait(); waitErr != nil {
		return fmt.Errorf("git archive %s: %w (%s)", pin, waitErr, strings.TrimSpace(stderr.String()))
	}
	if drainErr != nil {
		return fmt.Errorf("drain git archive %s stdout: %w", pin, drainErr)
	}
	return nil
}

func untarContained(r io.Reader, dest string) error {
	cleanDest := filepath.Clean(dest)
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(hdr.Name))
		rel, err := filepath.Rel(cleanDest, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("archive entry %q escapes %s", hdr.Name, cleanDest)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, tr)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(hdr.Linkname) {
				return fmt.Errorf("archive symlink %q uses absolute target %q", hdr.Name, hdr.Linkname)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), filepath.FromSlash(hdr.Linkname)))
			linkRel, err := filepath.Rel(cleanDest, resolved)
			if err != nil || linkRel == ".." || strings.HasPrefix(linkRel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("archive symlink %q -> %q escapes %s", hdr.Name, hdr.Linkname, cleanDest)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported archive entry %q type %d", hdr.Name, hdr.Typeflag)
		}
	}
}

func packageNativeCalibrationFixture(t *testing.T, dir, binary string) (string, packagefmt.TrustRoots) {
	t.Helper()
	describe := exec.CommandContext(t.Context(), binary)
	describe.Env = append(os.Environ(), "AIISDK_DESCRIBE=1")
	descriptor, err := describe.Output()
	if err != nil {
		t.Fatal(err)
	}
	const schema = "interfaces/" + nativeCalibrationInterfaceID + ".v1.schema.json"
	const entry = "variants/native/fixture"
	files := map[string][]byte{
		schema:                       descriptor,
		pluginhost.SubscriptionsFile: []byte(`[{"topic":"tool.called","operation":"observe","delivery":"calibration_v1"}]`),
	}
	for name, source := range map[string]string{
		entry:                      binary,
		"schemas/observe_in.json":  "testdata/native-calibration/schemas/observe_in.json",
		"schemas/observe_out.json": "testdata/native-calibration/schemas/observe_out.json",
	} {
		data, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = data
	}
	capabilities := []string{"ring4.kv"}
	variant := packagetest.VariantSpec{
		ID: "native", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
		Topology: packagefmt.HostTopology(), Runtime: "native_t3_component",
		Profile: "platform_reserved", Entrypoint: entry, Capabilities: capabilities,
	}
	iface := packagetest.InterfaceSpec{
		ID: nativeCalibrationInterfaceID, Version: 1, SchemaFile: schema, Methods: []string{"observe"},
	}
	const version = "1.0.0"
	manifest := packagetest.BuildManifestJSON(nativeCalibrationFixtureID, version, []packagetest.InterfaceSpec{iface},
		[]packagetest.VariantSpec{variant}, files, map[string]any{"capability_envelope": capabilities})
	spec := packagetest.PackageSpec{Root: nativeCalibrationFixtureID + "-" + version, Manifest: manifest, InstallFiles: files}
	root, status, err := packagetest.NewPlatformRelease("test_calibration_release")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.SignT3(&spec); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "calibration.aiiospkg")
	for path, payload := range map[string][]byte{
		archive: packagetest.Build(spec),
		filepath.Join(dir, packagetest.StatusFilePlatform): status,
	} {
		if err := os.WriteFile(path, payload, 0600); err != nil {
			t.Fatal(err)
		}
	}
	roots := packagefmt.TrustRoots{PlatformRelease: root.Env}
	roots.Revocation = packagefmt.LoadRevocationStatus(dir, roots, nil)
	return archive, roots
}

func newNativeCalibrationFixture(t *testing.T, configure func(*broker.Config)) nativeCalibrationFixture {
	t.Helper()
	sdkDir := os.Getenv("AII_PLUGIN_SDK_DIR")
	if sdkDir == "" {
		t.Skip("set AII_PLUGIN_SDK_DIR to the pinned checkout for the native calibration fixture")
	}
	dir := t.TempDir()
	binary := buildNativeCalibrationFixture(t, sdkDir, dir)
	archive, roots := packageNativeCalibrationFixture(t, dir, binary)
	st, err := store.NewForTest(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	verified, err := packagefmt.VerifyFile(archive, roots)
	if err != nil {
		t.Fatalf("verify calibration fixture archive: %v", err)
	}
	fixtureGrant := broker.Grant{KV: true}
	if verified.Tier == packagefmt.TierT3 && verified.Tier.PublisherProven() {
		fixtureGrant.PlatformRelease = true
	} else if verified.Tier.PublisherProven() {
		fixtureGrant.PublisherID = verified.PublisherID
	} else {
		fixtureGrant.PackageHash = verified.PackageHash
	}
	cfg := broker.Config{Store: st, Grants: map[string]broker.Grant{nativeCalibrationFixtureID: fixtureGrant}}
	if configure != nil {
		configure(&cfg)
	}
	b, err := broker.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reg := tools.NewRegistry(dir, nil, tools.Timeouts{})
	opts := &pluginhost.Options{Roots: roots, Broker: b, WorkerBinary: binary, PluginDataDir: filepath.Join(dir, "private")}
	active, err := pluginhost.Activate(t.Context(), archive, reg, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = active.Deactivate(context.Background()) })
	a := &App{toolReg: reg}
	a.startSubscriber(active)
	t.Cleanup(func() { a.stopSubscriberOf(active) })
	return nativeCalibrationFixture{archive, st, reg, opts, active, a}
}

func (f nativeCalibrationFixture) emit() {
	f.app.emitPluginEvent(pluginhost.TopicToolCalled, nativeCalibrationPayload())
}

func nativeCalibrationPayload() map[string]any {
	return map[string]any{"tool": "read", "failed": false, "duration_ms": int64(1), "actor": "main", "session": "fixture"}
}

func (f nativeCalibrationFixture) snapshot() map[string]any {
	sub := f.app.subscribers[nativeCalibrationFixtureID]
	return sub.Snapshot(f.active.RuntimeGeneration(), pluginhost.ActingSession{ID: "fixture"})
}

func (f nativeCalibrationFixture) stream(t *testing.T) string {
	t.Helper()
	stream, _ := f.snapshot()["stream_id"].(string)
	if stream == "" {
		t.Fatal("fixture has no calibration stream")
	}
	return stream
}

func (f nativeCalibrationFixture) requireValue(t *testing.T, key, expected string) {
	t.Helper()
	value, found, err := f.store.PluginKVGet(store.PluginScope{PluginID: nativeCalibrationFixtureID}, key)
	if err != nil || !found || value != expected {
		t.Fatalf("calibration value %q: got %q present=%v error=%v, want %q", key, value, found, err, expected)
	}
}

func calibrationFixtureKey(stream string, sequence uint64) string {
	return fmt.Sprintf("observation/%s/%d", stream, sequence)
}

func TestNativeCalibrationBrokerFailureKeepsOldBytes(t *testing.T) {
	f := newNativeCalibrationFixture(t, nil)
	stream := f.stream(t)
	key := calibrationFixtureKey(stream, 1)
	const priorBytes = "older opaque fixture bytes"
	if err := f.store.PluginKVPut(store.PluginScope{PluginID: nativeCalibrationFixtureID}, key, priorBytes, false, 10, 4096); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB().Exec(`CREATE TRIGGER reject_fixture_calibration_write BEFORE INSERT ON plugin_kv
  WHEN NEW.plugin_id='id.example.calibration-fixture'
  BEGIN SELECT RAISE(ABORT,'fixture broker write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	f.emit()
	awaitEvents(t, "failed native broker write settled", func() bool { return f.snapshot()["settled"] == uint64(1) })
	if f.snapshot()["loss_count"] != uint64(1) {
		t.Fatalf("failed durable write was acknowledged: %+v", f.snapshot())
	}
	f.requireValue(t, key, priorBytes)
	if _, err := f.store.DB().Exec("DROP TRIGGER reject_fixture_calibration_write"); err != nil {
		t.Fatal(err)
	}
	f.emit()
	awaitEvents(t, "a separate native delivery settled", func() bool { return f.snapshot()["settled"] == uint64(2) })
	if f.snapshot()["loss_count"] != uint64(1) {
		t.Fatalf("a recovered write erased the earlier loss or failed itself: %+v", f.snapshot())
	}
	f.requireValue(t, key, priorBytes)
	f.requireValue(t, calibrationFixtureKey(stream, 2), "received")
	stopNativeCalibrationFixture(t, f)
	f.requireValue(t, key, priorBytes)
}

func stopNativeCalibrationFixture(t *testing.T, f nativeCalibrationFixture) {
	t.Helper()
	active := &pluginhost.Activation{ID: nativeCalibrationFixtureID, Plugin: f.active}
	active.AdmitForTest()
	receipt, err := newPluginRuntime(f.app).Stop(t.Context(), active)
	if err != nil || !receipt.Established {
		t.Fatalf("native subscriber did not finish retirement: %+v %v", receipt, err)
	}
}

func TestNativeCalibrationRetirementDrainsBeforeSuccessor(t *testing.T) {
	var hold atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	f := newNativeCalibrationFixture(t, func(cfg *broker.Config) {
		cfg.InSAFE = func() bool {
			if hold.CompareAndSwap(true, false) {
				close(entered)
				<-release
			}
			return false
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	primeCalibrationRestartLimit(t, ctx, f.active)
	oldStream := f.stream(t)
	f.emit()
	awaitEvents(t, "predecessor wrote its first marker", func() bool { return f.snapshot()["settled"] == uint64(1) })
	f.requireValue(t, calibrationFixtureKey(oldStream, 1), "received")
	hold.Store(true)
	f.emit()
	waitCalibrationBoundary(t, ctx, entered, "native broker did not admit the held write")
	if killed, err := f.active.KillSupervisedChild(); err != nil || !killed {
		t.Fatalf("could not induce fixture worker failure: %v %v", killed, err)
	}
	waitCalibrationBoundary(t, ctx, f.active.Terminated(), "fixture worker did not terminate")
	old := &pluginhost.Activation{ID: nativeCalibrationFixtureID, Plugin: f.active}
	old.AdmitForTest()
	rt := newPluginRuntime(f.app)
	pending, err := rt.Stop(ctx, old)
	if err != nil || pending.Established || len(pending.Residue) == 0 || f.active.WaitIdle(0) {
		t.Fatalf("native retirement lost its held write: %+v %v", pending, err)
	}
	resume()
	awaitEvents(t, "predecessor's write drained", func() bool { return f.active.WaitIdle(0) })
	retired, err := rt.Stop(ctx, old)
	if err != nil || !retired.Established {
		t.Fatalf("retirement did not complete after drain: %+v %v", retired, err)
	}
	f.requireValue(t, calibrationFixtureKey(oldStream, 2), "received")
	checkNativeCalibrationSuccessor(t, ctx, f, oldStream)
}

func TestNativeCalibrationCancelledDeliveryKeepsRedirectBusy(t *testing.T) {
	var hold atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	f := newNativeCalibrationFixture(t, func(cfg *broker.Config) {
		cfg.InSAFE = func() bool {
			if hold.CompareAndSwap(true, false) {
				close(entered)
				<-release
			}
			return false
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	successor, err := pluginhost.ActivateShadow(ctx, f.archive, f.reg, f.opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = successor.CloseQuiet(context.Background()) })
	oldStream := f.stream(t)
	f.emit()
	awaitEvents(t, "predecessor wrote before cancellation", func() bool { return f.snapshot()["settled"] == uint64(1) })
	f.requireValue(t, calibrationFixtureKey(oldStream, 1), "received")
	delivery, cancelDelivery := context.WithCancel(ctx)
	defer cancelDelivery()
	hold.Store(true)
	admitted, done := f.callNativeCalibration(t, delivery, oldStream, 2)
	waitCalibrationBoundary(t, ctx, entered, "native broker did not enter the second write")
	cancelDelivery()
	if !errors.Is(admitted.Err(), context.Canceled) || ctx.Err() != nil {
		t.Fatalf("admitted native delivery context did not observe caller cancellation: child=%v parent=%v", admitted.Err(), ctx.Err())
	}
	if err := successor.Redirect(f.active); !errors.Is(err, pluginhost.ErrHandOverBusy) {
		t.Fatalf("redirect overtook the cancelled caller's held native broker write: %v", err)
	}
	resume()
	waitCalibrationBoundary(t, ctx, done, "cancelled native caller did not return after release")
	awaitEvents(t, "cancelled caller's admitted write drained", func() bool { return f.active.WaitIdle(0) })
	f.requireValue(t, calibrationFixtureKey(oldStream, 2), "received")
	if err := successor.Redirect(f.active); err != nil {
		t.Fatalf("redirect did not follow the drained predecessor write: %v", err)
	}
	verifyNativeCalibrationSuccessor(t, f, successor, oldStream)
}

func (f nativeCalibrationFixture) callNativeCalibration(t *testing.T, ctx context.Context, stream string, sequence uint64) (context.Context, <-chan struct{}) {
	t.Helper()
	source := f.app.subscribers[nativeCalibrationFixtureID]
	source.mu.Lock()
	if source.stream != stream || source.settled+1 != sequence || source.emitted+1 != sequence {
		source.mu.Unlock()
		t.Fatal("fixture has no next observation in the predecessor stream")
	}
	source.emitted = sequence
	generation := source.generation
	source.mu.Unlock()
	ctx = pluginhost.WithCalibrationDelivery(ctx, &pluginhost.CalibrationDelivery{
		Owner: f.active, Generation: generation, Sequence: sequence, Stream: stream, Source: source,
	})
	args := map[string]any{
		"stream_id": stream, "sequence": sequence, "topic": pluginhost.TopicToolCalled,
		"at": time.Now().UTC().Format(time.RFC3339Nano), "payload": nativeCalibrationPayload(),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.reg.Execute(ctx, pluginhost.ToolNameFor(nativeCalibrationFixtureID, "observe"), args)
	}()
	return ctx, done
}

func primeCalibrationRestartLimit(t *testing.T, ctx context.Context, active *pluginhost.ActivePlugin) {
	t.Helper()

	for i := 0; i < 5; i++ {
		pid, generation := active.SupervisedPid(), active.RuntimeGeneration()
		if killed, err := active.KillSupervisedChild(); err != nil || !killed {
			t.Fatalf("could not restart the fixture worker: %v %v", killed, err)
		}
		for active.SupervisedPid() == 0 || active.SupervisedPid() == pid || active.RuntimeGeneration() <= generation {
			select {
			case <-ctx.Done():
				t.Fatalf("fixture child restart %d: %v", i+1, ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
}

func waitCalibrationBoundary(t *testing.T, ctx context.Context, event <-chan struct{}, missing string) {
	t.Helper()
	select {
	case <-event:
	case <-ctx.Done():
		t.Fatal(missing, ctx.Err())
	}
}

func checkNativeCalibrationSuccessor(t *testing.T, ctx context.Context, f nativeCalibrationFixture, oldStream string) {
	t.Helper()
	successor, err := pluginhost.ActivateShadow(ctx, f.archive, f.reg, f.opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = successor.CloseQuiet(context.Background()) })
	if err := successor.Redirect(nil); err != nil {
		t.Fatal(err)
	}
	verifyNativeCalibrationSuccessor(t, f, successor, oldStream)
}

func verifyNativeCalibrationSuccessor(t *testing.T, f nativeCalibrationFixture, successor *pluginhost.ActivePlugin, oldStream string) {
	t.Helper()
	f.app.startSubscriber(successor)
	t.Cleanup(func() { f.app.stopSubscriberOf(successor) })
	f.active = successor
	newStream := f.stream(t)
	if newStream == oldStream || f.snapshot()["settled"] != uint64(0) {
		t.Fatalf("old delivery reached successor: %+v", f.snapshot())
	}
	f.emit()
	awaitEvents(t, "successor received its own delivery", func() bool { return f.snapshot()["settled"] == uint64(1) })
	if f.snapshot()["loss_count"] != uint64(0) || f.stream(t) != newStream {
		t.Fatalf("successor mixed generation or loss: %+v", f.snapshot())
	}
	f.requireValue(t, calibrationFixtureKey(newStream, 1), "received")
	f.requireValue(t, calibrationFixtureKey(oldStream, 1), "received")
	f.requireValue(t, calibrationFixtureKey(oldStream, 2), "received")
}

func writeTrailingPaddingTarAndExit() {

	time.AfterFunc(20*time.Second, func() { os.Exit(2) })
	tw := tar.NewWriter(os.Stdout)
	const payload = "padded-v1\n"
	if err := tw.WriteHeader(&tar.Header{
		Name: "marker.txt",
		Mode: 0o644,
		Size: int64(len(payload)),
	}); err != nil {
		os.Exit(3)
	}
	if _, err := io.WriteString(tw, payload); err != nil {
		os.Exit(4)
	}
	if err := tw.Close(); err != nil {
		os.Exit(5)
	}

	if _, err := os.Stdout.Write(make([]byte, 512<<10)); err != nil {
		os.Exit(6)
	}
	os.Exit(0)
}

func TestResolvePinnedSDKDir(t *testing.T) {
	if os.Getenv("AII_TEST_TAR_PADDING_HELPER") == "1" {
		writeTrailingPaddingTarAndExit()
		return
	}
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	repo := filepath.Join(t.TempDir(), "sdk")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "marker.txt"), []byte("pinned-v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "marker.txt")
	runGit(repo, "commit", "-q", "-m", "v1")
	pin := runGit(repo, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repo, "marker.txt"), []byte("newer-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "marker.txt")
	runGit(repo, "commit", "-q", "-m", "v2")
	head2 := runGit(repo, "rev-parse", "HEAD")

	type resolved struct {
		dir string
		err error
	}
	ahead := make(chan resolved, 1)
	aheadWork := t.TempDir()
	go func() {
		dir, err := resolvePinnedSDKDir(repo, pin, aheadWork)
		ahead <- resolved{dir, err}
	}()
	var (
		gotAhead string
		err      error
	)
	select {
	case r := <-ahead:
		gotAhead, err = r.dir, r.err
	case <-time.After(10 * time.Second):
		t.Fatal("resolvePinnedSDKDir deadlocked extracting the pin from a repo ahead of it")
	}
	if err != nil {
		t.Fatalf("ahead repo holding pin refused: %v", err)
	}
	if gotAhead == repo {
		t.Fatalf("expected extracted copy, got source repo %s", gotAhead)
	}
	body, err := os.ReadFile(filepath.Join(gotAhead, "marker.txt"))
	if err != nil || string(body) != "pinned-v1\n" {
		t.Fatalf("extracted pin content = %q err=%v, want pinned-v1", body, err)
	}
	if gotHead := runGit(repo, "rev-parse", "HEAD"); gotHead != head2 {
		t.Fatalf("source repo HEAD moved from %s to %s", head2, gotHead)
	}

	const missingPin = "0000000000000000000000000000000000000000"
	_, err = resolvePinnedSDKDir(repo, missingPin, t.TempDir())
	if err == nil {
		t.Fatal("missing commit pin must fail")
	}
	msg := err.Error()
	if strings.Contains(msg, "<nil>") || !strings.Contains(msg, missingPin) || !strings.Contains(msg, repo) || !strings.Contains(msg, head2) {
		t.Fatalf("missing-pin error lacks path/commit/HEAD context or contains <nil>: %q", msg)
	}

	runGit(repo, "checkout", "-q", "--detach", pin)
	gotExact, err := resolvePinnedSDKDir(repo, pin, t.TempDir())
	if err != nil || gotExact != repo {
		t.Fatalf("clean checkout at pin = %q err=%v, want %q", gotExact, err, repo)
	}

	if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = resolvePinnedSDKDir(repo, pin, t.TempDir())
	if err == nil {
		t.Fatal("dirty checkout at pin must fail")
	}
	dirtyMsg := err.Error()
	if strings.Contains(dirtyMsg, "<nil>") || !strings.Contains(dirtyMsg, pin) || !strings.Contains(dirtyMsg, repo) || !strings.Contains(dirtyMsg, "dirty.txt") {
		t.Fatalf("dirty-checkout error lacks path/pin/status context or contains <nil>: %q", dirtyMsg)
	}

	t.Run("early_extraction_error_reaps_large_archive_producer", func(t *testing.T) {
		bigRepo := filepath.Join(t.TempDir(), "big-sdk")
		if err := os.MkdirAll(bigRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit(bigRepo, "init", "-q")
		if err := os.WriteFile(filepath.Join(bigRepo, "aaa-blocker.txt"), []byte("block-first\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(bigRepo, "zzz-payload.bin"), bytes.Repeat([]byte("X"), 512<<10), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(bigRepo, "add", "aaa-blocker.txt", "zzz-payload.bin")
		runGit(bigRepo, "commit", "-q", "-m", "large archive")
		bigPin := runGit(bigRepo, "rev-parse", "HEAD")

		dest := filepath.Join(t.TempDir(), "dest")
		if err := os.MkdirAll(filepath.Join(dest, "aaa-blocker.txt"), 0o755); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- extractPinnedSDKTree(bigRepo, bigPin, dest)
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("expected extraction error when target file collides with a directory")
			}
			if !strings.Contains(err.Error(), "aaa-blocker.txt") {
				t.Fatalf("lost original extraction error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("extractPinnedSDKTree deadlocked waiting on git archive after early extraction error")
		}
	})

	t.Run("drains_trailing_tar_padding_before_wait", func(t *testing.T) {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		binDir := t.TempDir()
		if runtime.GOOS == "windows" {
			wrapper := fmt.Sprintf("@echo off\r\n\"%s\" \"-test.run=^TestResolvePinnedSDKDir$\"\r\n", exe)
			if err := os.WriteFile(filepath.Join(binDir, "git.cmd"), []byte(wrapper), 0o755); err != nil {
				t.Fatal(err)
			}
		} else {
			wrapper := fmt.Sprintf("#!/bin/sh\nexec '%s' -test.run=^TestResolvePinnedSDKDir$\n", strings.ReplaceAll(exe, "'", `'\''`))
			if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(wrapper), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("AII_TEST_TAR_PADDING_HELPER", "1")
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		sdkDir := t.TempDir()
		dest := filepath.Join(t.TempDir(), "dest")
		done := make(chan error, 1)
		go func() {
			done <- extractPinnedSDKTree(sdkDir, "deadbeef", dest)
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("extractPinnedSDKTree failed with trailing tar padding: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("extractPinnedSDKTree deadlocked waiting on producer with unread trailing tar padding")
		}
		body, err := os.ReadFile(filepath.Join(dest, "marker.txt"))
		if err != nil || string(body) != "padded-v1\n" {
			t.Fatalf("extracted marker.txt = %q err=%v, want %q", body, err, "padded-v1\n")
		}
	})

	t.Run("extracts_the_pins_bytes_where_git_converts_line_endings", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_COUNT", "1")
		t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
		t.Setenv("GIT_CONFIG_VALUE_0", "true")
		dest := filepath.Join(t.TempDir(), "dest")
		done := make(chan error, 1)
		go func() {
			done <- extractPinnedSDKTree(repo, pin, dest)
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("extract the pin with core.autocrlf=true: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("extractPinnedSDKTree deadlocked extracting the pin with core.autocrlf=true")
		}
		body, err := os.ReadFile(filepath.Join(dest, "marker.txt"))
		if err != nil || string(body) != "pinned-v1\n" {
			t.Fatalf("extracted pin content with core.autocrlf=true = %q err=%v, want %q", body, err, "pinned-v1\n")
		}
	})
}
