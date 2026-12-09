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

func TestN38r3InitAndRegisterSayMayBesideALegacyEntryAndAnUnrelatedResponder(t *testing.T) {
	const slot = "identity-3"
	dir := filepath.Join(t.TempDir(), slot)
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "serving.key"), 0o700); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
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
		t.Logf("N38R3_WORDS %s %q", verb, strings.ReplaceAll(said, strings.TrimPrefix(ln.Addr().String(), "127.0.0.1:"), "$PORT"))
		if code != install.ExitNotServing {
			t.Errorf("N38R3_FAIL %s: awaitServing answered %d, not %d", verb, code, install.ExitNotServing)
			continue
		}
		for _, want := range []string{"If that older aii is still running", "aii stop " + slot + "\n", "aii register " + slot + "\n"} {
			if !strings.Contains(said, want) {
				t.Errorf("N38R3_FAIL %s: the words do not say %q:\n%s", verb, want, said)
			}
		}
		if strings.Contains(said, "is from before the update") {
			t.Errorf("N38R3_FAIL %s: the words state as known that an older aii runs, from an Lstat:\n%s", verb, said)
		}
	}
}
