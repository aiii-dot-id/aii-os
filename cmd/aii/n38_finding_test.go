package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38MeasureWhatInitsWaitSaysOfTheSlotsProofAsItStands(t *testing.T) {
	slot := os.Getenv("AII_N38_SLOT")
	if slot == "" {
		t.Skip("AII_N38_SLOT names no scratch slot: nothing to measure")
	}
	port, err := strconv.Atoi(os.Getenv("AII_N38_PORT"))
	if err != nil {
		t.Fatalf("FIXTURE: AII_N38_PORT: %v", err)
	}
	old := servingWait
	servingWait = func(string) time.Duration { return 3 * time.Second }
	t.Cleanup(func() { servingWait = old })
	row := func(label string, port int) {
		var words bytes.Buffer
		code := awaitServing("init", "identity-n38", slot, port, &words)
		concluded := "PROVED (Started)"
		if code != 0 {
			concluded = "REFUSED exit=" + strconv.Itoa(code)
		}
		t.Logf("N38_F3 case=%s concluded=%s words=%q", label, concluded, strings.ReplaceAll(strings.ReplaceAll(words.String(), slot, "$SLOT"), strconv.Itoa(port), "$PORT"))
	}
	label := os.Getenv("AII_N38_CASE")
	if label != "forge" {
		row(label, port)
		return
	}
	raw, err := os.ReadFile(install.ServingKeyPath(slot))
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := hex.DecodeString(r.URL.Query().Get("c"))
		if err != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, hex.EncodeToString(install.ServingProof(key, c)))
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	row("forge-a-stand-in-holding-only-the-files-bytes", ln.Addr().(*net.TCPAddr).Port)
}
