package app

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/limits"
)

func TestUndeclaredCheckpointContinuationDoesNotClaimDeclaredToolBudget(t *testing.T) {
	runCase := func(t *testing.T, declareSteps bool) (recorded string, nextReq string) {
		t.Helper()
		app, dir := dispatchApp(t)
		defer stopApp(t, app)
		if err := writeFileForTest(filepath.Join(dir, "probe.txt"), "probe"); err != nil {
			t.Fatal(err)
		}

		if err := app.store.StartWorkSession(t.Context(), "ws_p07", "test checkpoint wording"); err != nil {
			t.Fatal(err)
		}
		floorCalls := 2

		if declareSteps {
			floorCalls = 50
		}
		if err := app.conv.SetTurnBounds(conversation.Bounds{
			Rounds:          limits.Of(30),
			TurnTokens:      limits.Of(200000),
			Calls:           limits.Of(100),
			Checkpoint:      conversation.Checkpoint{Calls: limits.Of(floorCalls), GraceRounds: 1, Slack: 2},
			ToolResultChars: 32000,
		}); err != nil {
			t.Fatal(err)
		}

		obs := fixtureModel(t, app, func(n int, w http.ResponseWriter) {
			reply := func() string {
				if declareSteps {
					switch n {
					case 1:
						return callReply("", toolCall("c1", "work", `{"action":"update","steps":1,"plan":"read probe"}`))
					case 2:
						return callReply("", toolCall("c2", "read", `{"path":"probe.txt"}`))
					case 3:
						return callReply("", toolCall("c3", "read", `{"path":"probe.txt"}`))
					case 4:
						return callReply("", toolCall("c4", "read", `{"path":"probe.txt"}`))
					case 5:
						return textReply("declared leg checkpointed")
					default:
						return textReply("continuation received")
					}
				}
				switch n {
				case 1:
					return callReply("", toolCall("c1", "read", `{"path":"probe.txt"}`))
				case 2:
					return callReply("", toolCall("c2", "read", `{"path":"probe.txt"}`))
				case 3:
					return callReply("", toolCall("c3", "read", `{"path":"probe.txt"}`))
				case 4:
					return textReply("undeclared leg checkpointed")
				default:
					return textReply("continuation received")
				}
			}()
			fmt.Fprint(w, reply)
		})

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := app.acquireTurn(ctx); err != nil {
			t.Fatal(err)
		}
		reply, err := app.observeChat(ctx, "begin work", func(kind, name, args string) {})
		if err != nil {
			t.Fatal(err)
		}
		waitUntil(t, sawRequest(obs, "budget checkpoint — continuation 1]"), "continuation leg reaching the model")
		waitUntil(t, func() bool { return !app.TurnActive() }, "continuation leg finishing")
		return recordedReply(t, app, reply), requestCarrying(t, obs, "budget checkpoint — continuation 1]")
	}

	t.Run("undeclared floor does not claim declared budget", func(t *testing.T) {
		rec, req := runCase(t, false)
		if strings.Contains(rec, "declared budget") {
			t.Fatalf("undeclared closing note falsely claimed declared budget: %q", rec)
		}
		if !strings.Contains(rec, "undeclared tool-call checkpoint after 3 tool calls") {
			t.Fatalf("undeclared closing note missing accurate cause: %q", rec)
		}
		if strings.Contains(req, "declared tool budget") {
			t.Fatalf("undeclared continuation prompt falsely claimed declared tool budget:\n%s", req)
		}
		if !strings.Contains(req, "Your previous turn ended at its undeclared tool-call checkpoint.") {
			t.Fatalf("undeclared continuation prompt missing accurate sentence:\n%s", req)
		}
	})

	t.Run("declared steps keeps declared budget wording", func(t *testing.T) {
		rec, req := runCase(t, true)
		if !strings.Contains(rec, "at its declared budget after 4 tool calls") {
			t.Fatalf("declared closing note lost declared budget wording: %q", rec)
		}
		if !strings.Contains(req, "Your previous turn ended at its declared tool budget.") {
			t.Fatalf("declared continuation prompt lost declared tool budget wording:\n%s", req)
		}
	})

}
