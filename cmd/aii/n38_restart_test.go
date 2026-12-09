package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38InitAndRegisterAskForARestartWhenAnOlderDaemonServes(t *testing.T) {
	const slot = "identity-3"
	dir := filepath.Join(t.TempDir(), slot)
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "serving.key"), []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := hex.DecodeString(r.URL.Query().Get("c"))
		if r.URL.Path != install.ServingRoute || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(hex.EncodeToString(install.ServingProof(key, c)) + "\n"))
	})}
	go srv.Serve(ln)
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	servingWait = func(string) time.Duration { return 0 }
	t.Cleanup(func() { servingWait = install.ConfiguredStartWait })

	for _, verb := range []string{"init", "register"} {
		var stderr bytes.Buffer
		code := awaitServing(verb, slot, dir, port, &stderr)
		said := stderr.String()
		t.Logf("N38_WORDS %s %q", verb, strings.ReplaceAll(said, strings.TrimPrefix(ln.Addr().String(), "127.0.0.1:"), "$PORT"))
		if code != install.ExitNotServing {
			t.Errorf("%s: awaitServing answered %d, not %d, beside an older daemon whose proof lies at the slot's top", verb, code, install.ExitNotServing)
			continue
		}
		for _, want := range []string{"from before the update", "aii stop " + slot + "\n", "aii register " + slot + "\n"} {
			if !strings.Contains(said, want) {
				t.Errorf("%s: the words do not say %q:\n%s", verb, want, said)
			}
		}
		for _, not := range []string{"another program holds the port", "dashboard-port"} {
			if strings.Contains(said, not) {
				t.Errorf("%s: the words say %q for the slot's own older daemon:\n%s", verb, not, said)
			}
		}
	}
}
