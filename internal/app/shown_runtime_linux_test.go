//go:build linux && !android

package app

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func ownUnlistableRuntimeDir(t *testing.T) (rt, which string) {
	t.Helper()
	uid := os.Geteuid()
	if uid == 0 {
		t.Skipf("NOT RUN as uid %d: root lists every directory, so none of its own is unlistable", uid)
	}
	rt = os.Getenv("XDG_RUNTIME_DIR")
	if st, err := os.Stat(rt); filepath.IsAbs(rt) && err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) == uid {
			if _, err := os.ReadDir(rt); err != nil {
				return rt, "inherited"
			}
		}
	}
	rt = filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(rt, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(rt, 0o700) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	return rt, "made by the test"
}

func TestTheAccountsOwnRuntimeDirectoryThatCannotBeListedStillRefusesAndIsSaidNotChecked(t *testing.T) {
	rt, which := ownUnlistableRuntimeDir(t)
	const said = "the host could not check whether it may be shown"
	app, _, proofURL := imageApp(t, &modelCapability{Effort: []string{}, Images: boolp(true)})
	t.Logf("RAN as uid %d with XDG_RUNTIME_DIR=%s (%s), the account's own, not listable", os.Geteuid(), rt, which)

	if _, _, ok := app.admitShownFile("uploads/proof.png"); ok {
		t.Error("the show door admits a file while the account's own unit directories cannot be looked at")
	}
	_, _, _, err := app.admitShown("uploads/proof.png")
	var unchecked *firewall.UncheckedError
	if !errors.As(err, &unchecked) {
		t.Errorf("the show door's rule answers %v, want a refusal for places that could not be checked", err)
	}

	t.Run("attached", func(t *testing.T) {
		const words = "what is this?"
		obs := fixtureModel(t, app, func(n int, w http.ResponseWriter) { fmt.Fprint(w, textReply("noted")) })
		attachedTurn(t, app, words, []string{"uploads/proof.png"})
		reqs := obs.snapshot()
		if len(reqs) == 0 {
			t.Fatal("no request was made")
		}
		if strings.Contains(reqs[0], proofURL) {
			t.Error("the file was sent")
		}
		text := requestText(t, reqs[0])
		if want := "[not shown to you: uploads/proof.png, " + said + "]"; !strings.Contains(text, want) {
			t.Errorf("the request does not say %q", want)
		}
		if strings.Contains(text, rt) {
			t.Errorf("the request names the runtime directory %s", rt)
		}
		if got := pictureNotices(t, app, store.ReasonNotShown, words); len(got) != 1 || got[0] != "uploads/proof.png, "+said {
			t.Errorf("the record beside the message: %q", got)
		}
	})

	t.Run("delivered into a running turn", func(t *testing.T) {
		const words = "and this picture, which came while you worked"
		steered := make(chan error, 1)
		obs := fixtureModel(t, app, func(n int, w http.ResponseWriter) {
			if n == 1 {
				ok, err := app.steer(roleOperator, words, nil, dashboard.WithAttachments(t.Context(), []string{"uploads/proof.png"}))
				if err == nil && !ok {
					err = fmt.Errorf("the steer was not queued")
				}
				steered <- err
				fmt.Fprint(w, callReply("", toolCall("r1", "ls", `{"path":"."}`)))
				return
			}
			fmt.Fprint(w, textReply("noted"))
		})
		operatorTurn(t, app, "start on the first one")
		if err := <-steered; err != nil {
			t.Fatal(err)
		}
		reqs := obs.snapshot()
		if len(reqs) != 2 {
			t.Fatalf("fixture rounds=%d", len(reqs))
		}
		if strings.Contains(reqs[1], proofURL) {
			t.Error("the file was sent")
		}
		text := requestText(t, reqs[1])
		if want := "[not shown to you: uploads/proof.png, " + said + "]"; !strings.Contains(text, want) {
			t.Errorf("the request does not say %q", want)
		}
		if strings.Contains(text, rt) {
			t.Errorf("the request names the runtime directory %s", rt)
		}
		if got := pictureNotices(t, app, store.ReasonNotShown, words); len(got) != 1 || got[0] != "uploads/proof.png, "+said {
			t.Errorf("the record beside the delivered message: %q", got)
		}
	})

	t.Run("read", func(t *testing.T) {
		obs := &contScript{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			if obs.add(string(body)) == 1 {
				_, _ = io.WriteString(w, callReply("", toolCall("c1", "read", `{"file_path":"uploads/proof.png"}`)))
				return
			}
			_, _ = io.WriteString(w, textReply("it is a page proof"))
		}))
		t.Cleanup(srv.Close)
		app.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "fake", MaxOutputTokens: 4096, Retries: -1, NoStream: true}))
		operatorTurn(t, app, "look at the proof you made")
		reqs := obs.snapshot()
		if len(reqs) != 2 {
			t.Fatalf("a read and an answer made %d requests", len(reqs))
		}
		if strings.Contains(reqs[1], proofURL) {
			t.Error("the file was sent")
		}
		text := requestText(t, reqs[1])
		if strings.Contains(text, "the file is gone") || strings.Contains(text, "is sent to you once") {
			t.Errorf("the read's answer says the file is gone, or sent:\n%s", text)
		}
		var content string
		if err := app.store.DB().QueryRow(`SELECT content FROM conversations WHERE kind='tool_result' AND json_extract(details, '$.tool')='read'`).Scan(&content); err != nil {
			t.Fatalf("the read's record: %v", err)
		}
		t.Logf("the read's answer on the record, as the floor's own gate says it: %q", content)
	})
}
