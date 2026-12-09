package install

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func n38Slot(t *testing.T) string {
	t.Helper()
	slot := t.TempDir()
	if err := os.Mkdir(filepath.Join(slot, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	return slot
}

func n38Answerer(t *testing.T, key []byte) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := hex.DecodeString(r.URL.Query().Get("c"))
		if r.URL.Path != ServingRoute || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(hex.EncodeToString(ServingProof(key, c)) + "\n"))
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

func n38Key(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func n38Put(t *testing.T, path string, key []byte) {
	t.Helper()
	if err := os.WriteFile(path, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestN38ProofIsWrittenInTheSlotsDataDirectory(t *testing.T) {
	slot := n38Slot(t)
	if _, err := WriteServingKey(slot); err != nil {
		t.Fatalf("WriteServingKey: %v", err)
	}
	want := filepath.Join(slot, "data", "serving.key")
	if ServingKeyPath(slot) != want {
		t.Errorf("ServingKeyPath = %s, want %s", ServingKeyPath(slot), want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Errorf("no proof at %s: %v", want, err)
	}
	if _, err := os.Stat(filepath.Join(slot, "serving.key")); err == nil {
		t.Errorf("a proof lies at the slot's top, where the identity's shell reads and replaces it")
	}
}

func TestN38NewStartRemovesTheProofAtTheOldPlace(t *testing.T) {
	slot := n38Slot(t)
	old := filepath.Join(slot, "serving.key")
	n38Put(t, old, n38Key(t))
	beside := filepath.Join(slot, "serving.key.keep")
	n38Put(t, beside, n38Key(t))
	if _, err := WriteServingKey(slot); err != nil {
		t.Fatalf("WriteServingKey: %v", err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Errorf("the old place %s still holds a proof after a new start: an older waiter after a rollback would read it", old)
	}
	if _, err := os.Stat(beside); err != nil {
		t.Errorf("a file beside the old place was touched: %v", err)
	}
}

func TestN38AnOlderDaemonsProofAtTheOldPlaceIsNotReadAndAsksForARestart(t *testing.T) {
	slot := n38Slot(t)
	key := n38Key(t)
	n38Put(t, filepath.Join(slot, "serving.key"), key)
	port := n38Answerer(t, key)
	err := WaitServing(port, slot, 0)
	if err == nil {
		t.Fatalf("WaitServing proved the slot from the proof at the old place: a fallback read of a place the identity's shell can replace")
	}
	msg := err.Error()
	t.Logf("N38_WORDS %q", strings.ReplaceAll(msg, itoaN38(port), "$PORT"))
	if !strings.Contains(msg, "restart it to finish the update") {
		t.Errorf("the words do not ask for a restart: %q", msg)
	}
	if strings.Contains(msg, "another program holds the port") {
		t.Errorf("the words blame another program for the slot's own older daemon: %q", msg)
	}
}

func TestN38AProofThatDoesNotMatchStaysAnotherProgram(t *testing.T) {
	slot := n38Slot(t)
	n38Put(t, filepath.Join(slot, "data", "serving.key"), n38Key(t))
	port := n38Answerer(t, n38Key(t))
	err := WaitServing(port, slot, 0)
	if err == nil {
		t.Fatalf("WaitServing proved a port answered under another key")
	}
	msg := err.Error()
	if !strings.Contains(msg, "another program holds the port") || strings.Contains(msg, "restarted") {
		t.Errorf("a mismatched proof is not reported as another program: %q", msg)
	}
}

func TestN38AProofInTheDataDirectoryIsProved(t *testing.T) {
	slot := n38Slot(t)
	key := n38Key(t)
	n38Put(t, filepath.Join(slot, "data", "serving.key"), key)
	if err := WaitServing(n38Answerer(t, key), slot, 0); err != nil {
		t.Errorf("WaitServing did not prove a dashboard holding the slot's proof in its data directory: %v", err)
	}
}

func itoaN38(n int) string {
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestN38NoProofAtEitherPlaceStaysAnotherProgram(t *testing.T) {
	slot := n38Slot(t)
	err := WaitServing(n38Answerer(t, n38Key(t)), slot, 0)
	if err == nil {
		t.Fatalf("WaitServing proved a slot that holds no proof")
	}
	msg := err.Error()
	if !strings.Contains(msg, "another program holds the port") || strings.Contains(msg, "restarted") {
		t.Errorf("no proof at either place is not reported as another program: %q", msg)
	}
}

func TestN38r2AStaleProofBesideAnOlderDaemonsAsksForARestart(t *testing.T) {
	slot := n38Slot(t)
	n38Put(t, filepath.Join(slot, "data", "serving.key"), n38Key(t))
	older := n38Key(t)
	n38Put(t, filepath.Join(slot, "serving.key"), older)
	err := WaitServing(n38Answerer(t, older), slot, 0)
	if err == nil {
		t.Fatalf("N38 r2-2: WaitServing proved the slot from the proof at the old place")
	}
	msg := err.Error()
	if !strings.Contains(msg, "restart it to finish the update") || strings.Contains(msg, "another program holds the port") {
		t.Errorf("N38 r2-2: a stale proof beside an older daemon's does not ask for a restart: %q", msg)
	}
}
