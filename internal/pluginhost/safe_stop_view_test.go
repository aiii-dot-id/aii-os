//go:build linux || darwin

package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/supervisor"
)

// Control 1 (the release lead's): a native child spawned through the real
// lane, with the operator's native view naming a directory, reads a file
// there; SAFE is entered mid-run; then the activation is stopped — its
// child reaped, its supervisor stopped — and nothing of it reads the
// directory any more. On main the child still ran and still read.
func TestSAFEStopsANativeChildThatReadsItsNativeView(t *testing.T) {
	skipWhereNativeIsRefused(t)
	requireWall(t)
	raw, err := os.ReadFile(fakechildBin)
	if err != nil {
		t.Fatal(err)
	}
	root := shortDir(t)
	view, models := filepath.Join(root, "view"), filepath.Join(root, "models")
	secret := filepath.Join(view, "what-the-view-shows.txt")
	for dir, file := range map[string]string{view: secret, models: filepath.Join(models, "read-on-request.fakechild-mode")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("held in the view"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res := &packagefmt.Result{
		Tier: packagefmt.TierT3,
		Manifest: &packagefmt.Manifest{ID: "org.example.native-view", Variants: []packagefmt.Variant{{
			VariantID: "native", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
			Topology: packagefmt.HostTopology(), ExecutionRuntime: "native_t3_component",
			AdmissionProfile: "platform_reserved", Entrypoint: "variants/native/child",
		}}},
		FileDigests: map[string]string{"variants/native/child": digestOf(raw)},
	}
	opts := &Options{NativeView: func() []string { return []string{view} }}
	sup, dir, _, err := startSupervisedNativeWith(context.Background(), res, &res.Manifest.Variants[0], raw, nil,
		opts, nil, startupAllowance(opts, res.Manifest.ID, nil), models, nil)
	if err != nil {
		t.Fatalf("native lane start: %v", err)
	}
	defer os.RemoveAll(dir)
	defer sup.Close()
	read := func() ([]byte, error) {
		frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":"r1","method":"invoke.call","params":{"path":%q}}`, secret)
		return sup.Invoke(context.Background(), []byte(frame))
	}
	resp, err := read()
	var answer struct {
		Result struct {
			Read, Refused string
		} `json:"result"`
	}
	if err != nil || json.Unmarshal(resp, &answer) != nil || answer.Result.Read != "held in the view" {
		t.Fatalf("control: before SAFE the native child reads the file its view shows: %v %s", err, resp)
	}
	pid := sup.Pid()
	if pid == 0 {
		t.Fatal("rig: no child")
	}

	ap := &ActivePlugin{ID: res.Manifest.ID, Runtime: "native_t3_component", Mode: ModeSupervised, sup: sup}
	if !ap.Native() {
		t.Fatal("the native lane's activation is not native")
	}
	if err := stopForSafe(t, ap); err != nil {
		t.Fatalf("SAFE's stop ends with the child reaped and its containment cleaned up: %v", err)
	}
	if state, _ := sup.State(); state != supervisor.StateStopped {
		t.Fatalf("after SAFE's stop the supervisor is %s", state)
	}
	if sup.Pid() != 0 {
		t.Fatal("after SAFE's stop the supervisor still names a live child")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the native child's process %d is still there after SAFE's stop: %v", pid, err)
	}
	// And nothing of it reads the directory again: no call reaches a child,
	// and none is started behind the stop, several restart backoffs later.
	time.Sleep(500 * time.Millisecond)
	var unavailable *supervisor.UnavailableError
	if _, err := read(); !errors.As(err, &unavailable) {
		t.Fatalf("after SAFE's stop a call still reached a child: %v", err)
	}
	if n := sup.Restarts(); n != 0 || sup.Pid() != 0 {
		t.Fatalf("a native child was started again behind SAFE's stop: restarts=%d pid=%d", n, sup.Pid())
	}
}
