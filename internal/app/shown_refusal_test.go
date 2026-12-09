package app

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

const (
	saidUnchecked = "the host could not check whether it may be shown"
	saidRefused   = "its name or its place is one the host keeps, so it is not shown"
)

const causeOnlyTheLogHolds = "open /host-only/place/of/another: permission denied"

var controlPNG = func() []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 5, 2))); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

type brokenLook struct {
	tools.Gate
	base, at string
	err      error
}

func (l brokenLook) Admit(op, path string) (dir, rel string, err error) {
	if l.at == "admit" && filepath.Base(path) == l.base {
		return "", "", l.err
	}
	return l.Gate.Admit(op, path)
}

func (l brokenLook) Held(file os.FileInfo, by *os.File) error {
	if l.at == "held" && file != nil && file.Name() == l.base {
		return l.err
	}
	return l.Gate.Held(file, by)
}

var doorEnds = []struct {
	name, at string
	err      error
	said     string
}{
	{"could not be checked, at the name", "admit", &firewall.UncheckedError{Places: []string{"sub.start"}, Reason: causeOnlyTheLogHolds}, saidUnchecked},
	{"could not be checked, of the opened file", "held", &firewall.UncheckedError{Places: []string{"sub.start"}, Reason: causeOnlyTheLogHolds}, saidUnchecked},
	{"an error of no known kind that says outside sandbox", "admit", errors.New("outside sandbox: protected path: " + causeOnlyTheLogHolds), saidUnchecked},
	{"refused by the rule, at the name", "admit", &tools.SubstrateError{Rule: &firewall.Rule{ID: "test.kept", Reason: causeOnlyTheLogHolds}}, saidRefused},
	{"refused by the rule, of the opened file", "held", &tools.SubstrateError{Rule: &firewall.Rule{ID: "test.kept", Reason: causeOnlyTheLogHolds}}, saidRefused},
	{"outside the identity's world", "admit", tools.ErrOutsideSandbox, saidRefused},
}

func doorApp(t *testing.T, at string, err error) (app *App, proofURL, controlURL string) {
	t.Helper()
	app, _, proofURL = imageApp(t, &modelCapability{Effort: []string{}, Images: boolp(true)})
	if err := os.WriteFile(filepath.Join(app.configSnapshot().Tools.CWD, "uploads", "control.png"), controlPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		prev := shownLook
		t.Cleanup(func() { shownLook = prev })
		shownLook = func(r *tools.Registry) tools.Gate {
			return brokenLook{Gate: prev(r), base: "proof.png", at: at, err: err}
		}
	}
	return app, proofURL, "data:image/png;base64," + base64.StdEncoding.EncodeToString(controlPNG)
}

func noneOfTheCause(t *testing.T, sent string) {
	t.Helper()
	for _, part := range []string{causeOnlyTheLogHolds, "/host-only", "permission denied", "test.kept", "sub.start"} {
		if strings.Contains(sent, part) {
			t.Errorf("the request holds %q, which is the system's and the log's, not a model's", part)
		}
	}
}

func TestAnAttachedFileTheShowDoorDidNotOpenIsSaidWithItsClassAndNotSent(t *testing.T) {
	for _, c := range doorEnds {
		t.Run(c.name, func(t *testing.T) {
			app, proofURL, controlURL := doorApp(t, c.at, c.err)
			const words = "what are these two?"
			obs := fixtureModel(t, app, func(n int, w http.ResponseWriter) { fmt.Fprint(w, textReply("noted")) })
			attachedTurn(t, app, words, []string{"uploads/proof.png", "uploads/control.png"})
			reqs := obs.snapshot()
			if len(reqs) == 0 {
				t.Fatal("no request was made")
			}
			if strings.Contains(reqs[0], proofURL) {
				t.Error("the file the show door did not open was sent")
			}
			if strings.Count(reqs[0], controlURL) != 1 {
				t.Errorf("the permitted file beside it was sent %d times, want once", strings.Count(reqs[0], controlURL))
			}
			text := requestText(t, reqs[0])
			if !strings.Contains(text, "[your operator attached a file: uploads/proof.png]") {
				t.Error("the file the show door did not open lost its line")
			}
			if want := "[not shown to you: uploads/proof.png, " + c.said + "]"; !strings.Contains(text, want) {
				t.Errorf("the request does not say %q", want)
			}
			if strings.Contains(text, "[not shown to you: uploads/control.png") {
				t.Error("the permitted file is said not to be shown")
			}
			if got := pictureNotices(t, app, store.ReasonNotShown, words); len(got) != 1 || got[0] != "uploads/proof.png, "+c.said {
				t.Errorf("the record beside the message: %q, want one notice of %q", got, c.said)
			}
			noneOfTheCause(t, reqs[0])
		})
	}
}

func TestAFileDeliveredIntoARunningTurnThatTheShowDoorDidNotOpenIsToldWithItsClass(t *testing.T) {
	for _, c := range doorEnds {
		t.Run(c.name, func(t *testing.T) {
			app, proofURL, controlURL := doorApp(t, c.at, c.err)
			const words = "and these two, which came while you worked"
			steered := make(chan error, 1)
			obs := fixtureModel(t, app, func(n int, w http.ResponseWriter) {
				if n == 1 {
					ok, err := app.steer(roleOperator, words, nil, dashboard.WithAttachments(t.Context(), []string{"uploads/proof.png", "uploads/control.png"}))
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
			if strings.Contains(reqs[1], proofURL) || strings.Contains(reqs[1], controlURL) {
				t.Error("a file delivered into a running turn was sent")
			}
			text := requestText(t, reqs[1])
			if want := "[not shown to you: uploads/proof.png, " + c.said + "]"; !strings.Contains(text, want) {
				t.Errorf("the request does not say %q", want)
			}
			if want := "[not shown to you: uploads/control.png, it came while a turn was running"; !strings.Contains(text, want) {
				t.Errorf("the permitted file beside it is not told as any delivered file is: no %q", want)
			}
			got := pictureNotices(t, app, store.ReasonNotShown, words)
			if len(got) != 2 || got[0] != "uploads/proof.png, "+c.said || !strings.Contains(got[1], "uploads/control.png, it came while a turn was running") {
				t.Errorf("the record beside the delivered message: %q", got)
			}
			noneOfTheCause(t, reqs[1])
		})
	}
}

func readsBoth(t *testing.T, app *App) *contScript {
	t.Helper()
	obs := &contScript{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if obs.add(string(body)) == 1 {
			_, _ = io.WriteString(w, callReply("", toolCall("c1", "read", `{"file_path":"uploads/proof.png"}`), toolCall("c2", "read", `{"file_path":"uploads/control.png"}`)))
			return
		}
		_, _ = io.WriteString(w, textReply("they are page proofs"))
	}))
	t.Cleanup(srv.Close)
	app.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "fake", MaxOutputTokens: 4096, Retries: -1, NoStream: true}))
	return obs
}

func readRecords(t *testing.T, app *App) []string {
	t.Helper()
	rows, err := app.store.DB().Query(`SELECT content FROM conversations WHERE kind='tool_result' AND json_extract(details, '$.tool')='read' ORDER BY turn_seq`)
	if err != nil {
		t.Fatalf("the reads' records: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			t.Fatal(err)
		}
		out = append(out, content)
	}
	return out
}

func TestAFileReadThatTheShowDoorDidNotOpenIsSaidWithItsClassAndNotSent(t *testing.T) {
	for _, c := range doorEnds {
		t.Run(c.name, func(t *testing.T) {
			app, proofURL, controlURL := doorApp(t, c.at, c.err)
			obs := readsBoth(t, app)
			operatorTurn(t, app, "look at the two proofs you made")
			reqs := obs.snapshot()
			if len(reqs) != 2 {
				t.Fatalf("two reads and an answer made %d requests", len(reqs))
			}
			if strings.Contains(reqs[1], proofURL) {
				t.Error("the file the show door did not open was sent")
			}
			if strings.Count(reqs[1], controlURL) != 1 {
				t.Errorf("the permitted file read beside it was sent %d times, want once", strings.Count(reqs[1], controlURL))
			}
			text := requestText(t, reqs[1])
			want := "[it is not shown to you: " + c.said + "]"
			if !strings.Contains(text, want) {
				t.Errorf("the read's answer in the request does not say %q", want)
			}
			if strings.Contains(text, "the file is gone") {
				t.Error("the read's answer says the file is gone, of a file that is there")
			}
			records := readRecords(t, app)
			if len(records) != 2 || !strings.Contains(records[0], want) || !strings.Contains(records[1], "the picture is sent to you once") {
				t.Errorf("the reads' records: %q, want the first to say %q and the second that its picture is sent", records, want)
			}
			noneOfTheCause(t, reqs[1])
		})
	}
}

func TestAFileThatIsGoneIsStillSaidGone(t *testing.T) {
	t.Run("attached", func(t *testing.T) {
		app, _, controlURL := doorApp(t, "", nil)
		const words = "what are these two?"
		obs := fixtureModel(t, app, func(n int, w http.ResponseWriter) { fmt.Fprint(w, textReply("noted")) })
		attachedTurn(t, app, words, []string{"uploads/missing.png", "uploads/control.png"})
		reqs := obs.snapshot()
		if len(reqs) == 0 {
			t.Fatal("no request was made")
		}
		text := requestText(t, reqs[0])
		if !strings.Contains(text, "[your operator attached a file: uploads/missing.png]") || strings.Contains(text, "[not shown to you:") {
			t.Errorf("a file that is gone is told by more, or less, than its line:\n%s", text)
		}
		if strings.Count(reqs[0], controlURL) != 1 {
			t.Errorf("the permitted file beside it was sent %d times, want once", strings.Count(reqs[0], controlURL))
		}
		if got := pictureNotices(t, app, store.ReasonNotShown, words); len(got) != 0 {
			t.Errorf("the record beside the message: %q, want none", got)
		}
	})
	t.Run("read", func(t *testing.T) {
		app, proofURL, _ := doorApp(t, "", nil)
		proof := filepath.Join(app.configSnapshot().Tools.CWD, "uploads", "proof.png")
		prev := shownStep
		t.Cleanup(func() { shownStep = prev })
		shownStep = func(step string) {
			if step == "admitted" {
				_ = os.Remove(proof)
			}
		}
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
			t.Error("a file that is gone was sent")
		}
		if text := requestText(t, reqs[1]); !strings.Contains(text, "[it is not shown to you: the file is gone or holds no picture now]") {
			t.Errorf("the read's answer does not say the file is gone:\n%s", text)
		}
	})
}
