//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38TheLauncherBesideAnOlderDaemonOpensNothingAndAsksForARestart(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"data", install.ConfigDirName} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, install.ConfigDirName, install.ConfigFileName), []byte(`{"dashboard":{"start_wait_seconds":5}}`), 0o600); err != nil {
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

	var opened []string
	err = waitServing(port, "http://127.0.0.1", dir, func(u string) error { opened = append(opened, u); return nil })
	if len(opened) != 0 {
		t.Errorf("the launcher opened %v on the proof an older daemon kept at the slot's top", opened)
	}
	if err == nil {
		t.Fatalf("the launcher's wait succeeded beside an older daemon whose proof lies at the slot's top")
	}
	t.Logf("N38_WORDS launcher %q", err.Error())
	if !strings.Contains(err.Error(), "restart it to finish the update") || strings.Contains(err.Error(), "another program holds the port") {
		t.Errorf("the launcher's words do not ask for a restart: %q", err)
	}
}
