package mobile

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/agentmemory"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/coder/websocket"
)

func writeDisposableNote(t *testing.T, base, rel, body string) {
	t.Helper()
	dst := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func plantAllSevenAgentRoots(t *testing.T) (root string, env map[string]string) {
	t.Helper()
	root = t.TempDir()
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "xdg")
	appdata := filepath.Join(root, "appdata")
	localappdata := filepath.Join(root, "localappdata")
	claude := filepath.Join(root, "claude")
	codex := filepath.Join(root, "codex")

	writeDisposableNote(t, claude, "projects/demo/memory/MEMORY.md", "planted claude cli note")
	writeDisposableNote(t, codex, "memories/MEMORY.md", "planted codex cli note")
	writeDisposableNote(t, home, ".claude/projects/demo/memory/MEMORY.md", "planted home claude note")
	writeDisposableNote(t, home, ".codex/memories/MEMORY.md", "planted home codex note")
	writeDisposableNote(t, home, "Library/Application Support/Claude/local-agent-mode-sessions/a/b/spaces/c/memory/note.md", "planted mac desktop note")
	writeDisposableNote(t, xdg, "Claude/local-agent-mode-sessions/a/b/spaces/c/memory/note.md", "planted xdg desktop note")
	writeDisposableNote(t, appdata, "Claude/local-agent-mode-sessions/a/b/spaces/c/memory/note.md", "planted appdata desktop note")
	writeDisposableNote(t, localappdata, "Packages/Claude_pzs8sxrjxfjjc/LocalCache/Roaming/Claude/local-agent-mode-sessions/a/b/spaces/c/memory/note.md", "planted packaged desktop note")

	return root, map[string]string{
		"HOME":              home,
		"USERPROFILE":       home,
		"XDG_CONFIG_HOME":   xdg,
		"APPDATA":           appdata,
		"LOCALAPPDATA":      localappdata,
		"CLAUDE_CONFIG_DIR": claude,
		"CODEX_HOME":        codex,
	}
}

func withEnvOverrides(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, drop := overrides[k]; drop {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func isWithinRoot(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	absP, errP := filepath.Abs(path)
	absR, errR := filepath.Abs(root)
	if errP != nil || errR != nil {
		return false
	}
	rel, err := filepath.Rel(absR, absP)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func TestMobileAgentNotesPlantedWorldControl(t *testing.T) {
	_, planted := plantAllSevenAgentRoots(t)
	clean := t.TempDir()
	clearAll := func(t *testing.T) {
		t.Helper()
		t.Setenv("HOME", filepath.Join(clean, "home"))
		t.Setenv("USERPROFILE", filepath.Join(clean, "home"))
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(clean, "xdg"))
		t.Setenv("APPDATA", filepath.Join(clean, "appdata"))
		t.Setenv("LOCALAPPDATA", filepath.Join(clean, "localappdata"))
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(clean, "claude"))
		t.Setenv("CODEX_HOME", filepath.Join(clean, "codex"))
	}

	t.Run("claude_config_dir_planted", func(t *testing.T) {
		clearAll(t)
		t.Setenv("CLAUDE_CONFIG_DIR", planted["CLAUDE_CONFIG_DIR"])
		if !agentmemory.Present(agentmemory.DefaultStores()) {
			t.Fatal("planted CLAUDE_CONFIG_DIR was not detected by DefaultStores")
		}
	})
	t.Run("codex_home_planted", func(t *testing.T) {
		clearAll(t)
		t.Setenv("CODEX_HOME", planted["CODEX_HOME"])
		if !agentmemory.Present(agentmemory.DefaultStores()) {
			t.Fatal("planted CODEX_HOME was not detected by DefaultStores")
		}
	})
	t.Run("platform_home_planted", func(t *testing.T) {
		clearAll(t)
		t.Setenv("HOME", planted["HOME"])
		t.Setenv("USERPROFILE", planted["USERPROFILE"])
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		t.Setenv("CODEX_HOME", "")
		if !agentmemory.Present(agentmemory.DefaultStores()) {
			t.Fatal("planted HOME/.claude and HOME/.codex were not detected by DefaultStores")
		}
	})
}

func requestMobileAgentNotesCopy(t *testing.T, r *Runtime) dashboard.ServerMessage {
	t.Helper()
	base := r.DashboardURL()
	token, err := r.DashboardAccessTokenForOrigin(strings.TrimSuffix(base, "/"))
	if err != nil {
		t.Fatalf("DashboardAccessTokenForOrigin: %v", err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(base+"auth/token", "text/plain", strings.NewReader(token))
	if err != nil {
		t.Fatalf("POST /auth/token: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || len(resp.Cookies()) != 1 {
		t.Fatalf("sign-in failed: status=%d cookies=%d", resp.StatusCode, len(resp.Cookies()))
	}
	header := http.Header{}
	header.Set("Cookie", resp.Cookies()[0].String())
	header.Set("Origin", strings.TrimSuffix(base, "/"))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"ws?interaction_version=1", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer conn.CloseNow()
	hello := `{"type":"hello","page_key":"` + resp.Header.Get("Aii-Page-Key") + `"}`
	if err := conn.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	const reqID = "mobile-agent-notes-isolation"
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"agent_notes_copy","request_id":"`+reqID+`"}`)); err != nil {
		t.Fatalf("write agent_notes_copy request: %v", err)
	}
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("ws read waiting for agent_notes_copy reply: %v", err)
		}
		var msg dashboard.ServerMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.RequestID == reqID {
			return msg
		}
	}
}

func TestMobileAgentNotesIsolation(t *testing.T) {
	if os.Getenv("AII_TEST_MOBILE_AGENT_NOTES_HELPER") == "1" {
		plantedRoot := os.Getenv("AII_TEST_PLANTED_ROOT")
		if plantedRoot == "" {
			t.Fatal("missing AII_TEST_PLANTED_ROOT in helper")
		}
		for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
			v := os.Getenv(k)
			if isWithinRoot(v, plantedRoot) {
				t.Errorf("env %s leaked planted host root %q (got %q)", k, plantedRoot, v)
			}
		}
		if agentmemory.Present(agentmemory.DefaultStores()) {
			t.Errorf("agentmemory.Present(DefaultStores()) was true under mobile TestMain; stores=%+v", agentmemory.DefaultStores())
		}
		home, cfgPath, _ := phoneWithAnIdentity(t)
		r, err := Start(cfgPath, home, newTestKeystore())
		if err != nil {
			t.Fatalf("mobile.Start: %v", err)
		}
		t.Cleanup(func() { stopRuntime(t, r) })
		if why, safe := r.a.SafeMode(); safe {
			t.Fatalf("mobile live runtime entered SAFE before agent_notes_copy: %s", why)
		}
		reply := requestMobileAgentNotesCopy(t, r)
		if reply.Type != "sandbox" {
			t.Errorf("agent_notes_copy returned type=%q code=%q message=%q, want sandbox", reply.Type, reply.RequestErrorCode, reply.Message)
		}
		if reply.Sandbox == nil || reply.Sandbox.AgentNotes == nil {
			t.Errorf("agent_notes_copy reply missing sandbox.agent_notes: %+v", reply)
		} else if reply.Sandbox.AgentNotes.Copied {
			t.Errorf("agent_notes_copy reported copied=true from planted host roots: folder=%q message=%q", reply.Sandbox.AgentNotes.Folder, reply.Message)
		}
		const wantNoStore = "No store of other AI agents' notes is on this machine; nothing was copied."
		if reply.Message != wantNoStore {
			t.Errorf("agent_notes_copy message = %q, want %q", reply.Message, wantNoStore)
		}
		if _, err := os.Lstat(filepath.Join(home, agentmemory.Folder)); !os.IsNotExist(err) {
			t.Errorf("agent_notes_copy created %s in mobile home from planted host roots (lstat err=%v)", agentmemory.Folder, err)
		}
		return
	}

	plantedRoot, planted := plantAllSevenAgentRoots(t)
	clean := t.TempDir()
	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "named_cli_roots_isolated",
			env: map[string]string{
				"HOME":              filepath.Join(clean, "home1"),
				"USERPROFILE":       filepath.Join(clean, "home1"),
				"XDG_CONFIG_HOME":   filepath.Join(clean, "xdg1"),
				"APPDATA":           filepath.Join(clean, "appdata1"),
				"LOCALAPPDATA":      filepath.Join(clean, "localappdata1"),
				"CLAUDE_CONFIG_DIR": planted["CLAUDE_CONFIG_DIR"],
				"CODEX_HOME":        planted["CODEX_HOME"],
			},
		},
		{
			name: "platform_home_and_config_roots_isolated",
			env: map[string]string{
				"HOME":              planted["HOME"],
				"USERPROFILE":       planted["USERPROFILE"],
				"XDG_CONFIG_HOME":   planted["XDG_CONFIG_HOME"],
				"APPDATA":           planted["APPDATA"],
				"LOCALAPPDATA":      planted["LOCALAPPDATA"],
				"CLAUDE_CONFIG_DIR": "",
				"CODEX_HOME":        "",
			},
		},
		{
			name: "all_seven_roots_isolated",
			env:  planted,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			overrides := map[string]string{
				"AII_TEST_MOBILE_AGENT_NOTES_HELPER": "1",
				"AII_TEST_PLANTED_ROOT":              plantedRoot,
			}
			for k, v := range tc.env {
				overrides[k] = v
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestMobileAgentNotesIsolation$")
			cmd.Env = withEnvOverrides(os.Environ(), overrides)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("isolated mobile subprocess failed (%v):\n%s", err, string(out))
			}
		})
	}
}
