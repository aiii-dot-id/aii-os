//go:build ignore

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/coder/websocket"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"strings"
	"time"
)

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 125*time.Second)
	defer cancel()
	origin := "http://127.0.0.1:18722"
	token, err := exec.CommandContext(ctx, "/usr/bin/aii", "dashboard-token", "-dir", "/home/wallcheck/.aii/identity-0").Output()
	die(err)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/auth/token", strings.NewReader(strings.TrimSpace(string(token))))
	die(err)
	resp, err := client.Do(req)
	die(err)
	resp.Body.Close()
	if resp.StatusCode != 204 {
		die(fmt.Errorf("dashboard sign-in %d", resp.StatusCode))
	}
	key := resp.Header.Get("Aii-Page-Key")
	if key == "" {
		die(fmt.Errorf("no page key"))
	}
	conn, _, err := websocket.Dial(ctx, "ws://127.0.0.1:18722/ws?interaction_version=1", &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Origin": []string{origin}}})
	die(err)
	defer conn.CloseNow()
	conn.SetReadLimit(64 << 20)
	send := func(m map[string]any) {
		b, e := json.Marshal(m)
		die(e)
		die(conn.Write(ctx, websocket.MessageText, b))
	}
	receive := func() map[string]any {
		_, b, e := conn.Read(ctx)
		die(e)
		var m map[string]any
		die(json.Unmarshal(b, &m))
		return m
	}
	send(map[string]any{"type": "hello", "page_key": key})
	send(map[string]any{"type": "genesis", "request_id": "d601-birth", "genesis": map[string]string{"provider": "Local server", "model": "org/d601-fixture", "api_key": "", "endpoint": "http://127.0.0.1:18721/v1"}})
	for {
		m := receive()
		if m["type"] == "error" {
			die(fmt.Errorf("genesis: %v", m["message"]))
		}
		if m["type"] == "response" && m["done"] == true {
			fmt.Println("genesis_response")
			break
		}
	}
	send(map[string]any{"type": "chat", "request_id": "d601-operator", "message": "D601_PUBLIC_SHELL_CHECK. Use the shell tool once to run the harmless command printf stock-shell-ok, then report the result."})
	recorded := false
	for {
		m := receive()
		if m["type"] == "error" {
			die(fmt.Errorf("chat: %v", m["message"]))
		}
		if m["type"] == "chat_receipt" && m["request_id"] == "d601-operator" {
			if recorded {
				die(fmt.Errorf("duplicate operator receipt"))
			}
			recorded = true
			fmt.Println("chat_receipt")
		}
		if m["type"] == "response" && m["done"] == true && strings.Contains(fmt.Sprint(m["message"]), "D601 fixture turn complete.") {
			if !recorded {
				die(fmt.Errorf("missing operator receipt"))
			}
			fmt.Println("final_response")
			break
		}
	}
}
