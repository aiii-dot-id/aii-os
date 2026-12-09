//go:build !windows

package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestAShellCallsExitStatusReachesItsRecord(t *testing.T) {
	for _, c := range []struct {
		name, command string
		ceiling       int
		want          sql.NullInt64
		endsWith      string
		outcome, code string
	}{
		{"a clean exit", "true", 0, sql.NullInt64{Int64: 0, Valid: true}, "", "succeeded", ""},
		{"a non-zero exit", "echo begun; exit 3", 0, sql.NullInt64{Int64: 3, Valid: true}, "[exit status 3]", "failed", "SHELL_EXIT"},
		{"a non-zero exit after more output than the record keeps", "seq 1 2000; exit 3", 0, sql.NullInt64{Int64: 3, Valid: true}, "[exit status 3]", "failed", "SHELL_EXIT"},
		{"ended by the ceiling: no status", "echo begun; sleep 30", 1, sql.NullInt64{}, "partial]", "failed", "SHELL_TIMEOUT"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newVoiceApp(t)
			a.toolReg = tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{ShellSeconds: c.ceiling})
			args, err := json.Marshal(map[string]string{"command": c.command})
			if err != nil {
				t.Fatal(err)
			}
			loop := conversation.New(&argsScript{tool: "shell", args: string(args)}, appToolExecutor{a}, appToolDefiner{a}, appTranscript{st: a.store}, nil, testLoop(conversation.Config{}))
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := loop.Run(ctx, "system", []llm.Message{{Role: "user", Content: "go"}}); err != nil {
				t.Fatal(err)
			}
			var status sql.NullInt64
			var content, outcome, code string
			if err := a.store.DB().QueryRow(`SELECT json_extract(details, '$.exit_status'), content, outcome, COALESCE(json_extract(details, '$.reason_code'),'') FROM conversations WHERE kind='tool_result' AND json_extract(details, '$.tool')='shell'`).Scan(&status, &content, &outcome, &code); err != nil {
				t.Fatalf("the shell's result: %v", err)
			}
			if outcome != c.outcome || code != c.code {
				t.Fatalf("recorded %s (%q), want %s (%q)", outcome, code, c.outcome, c.code)
			}
			if status != c.want {
				t.Fatalf("recorded exit status %+v, want %+v", status, c.want)
			}

			endsWith := c.endsWith
			if c.code == "SHELL_TIMEOUT" {
				endsWith = endedRecordEnd(runtime.GOOS, c.endsWith)
			}
			if !strings.HasSuffix(content, endsWith) {
				t.Fatalf("the record's text ends …%q, want it to end %q", content[max(0, len(content)-90):], endsWith)
			}
		})
	}
}

func endedRecordEnd(goos, bracket string) string {
	switch goos {
	case "linux":
		return bracket + "\nLinux: the host asked this command's process group to end. A process the command started in a session of its own (setsid, a daemon) is outside that group and may still be running."
	case "darwin":
		return bracket + "\nmacOS: the host asked this command's process group to end. A process the command started in a session of its own (setsid, a daemon) is outside that group and may still be running."
	}
	return bracket
}

func TestAnEndedRecordsEndIsItsBracketAndTheWholeNamedLimit(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		want := endedRecordEnd(goos, "partial]")
		good := "begun\n[timed out after 1s — no exit status; output above is partial]" + want[len("partial]"):]
		if !strings.HasSuffix(good, want) {
			t.Fatalf("%s: the record as built does not end as wanted: %q", goos, good)
		}
		line := want[len("partial]\n"):]
		dot := strings.Index(line, ". ") + 2
		dropped := "begun\n[timed out after 1s — no exit status; output above is partial]\n" + line[:strings.Index(line, ": ")+2] + line[dot:]
		inserted := "begun\n[timed out after 1s — no exit status; output above is partial]\nanother line\n" + line
		for name, rec := range map[string]string{"the host's signal dropped": dropped, "a line inserted": inserted} {
			if strings.HasSuffix(rec, want) {
				t.Errorf("%s, %s: a record that is not the built words still ends as wanted: %q", goos, name, rec)
			}
			if !strings.HasSuffix(rec, "is outside that group and may still be running.") {
				t.Errorf("%s, %s: the control does not keep the limit's last words: %q", goos, name, rec)
			}
		}
	}
	if got := endedRecordEnd("windows", "partial]"); got != "partial]" {
		t.Errorf("elsewhere the record ends at its bracket: %q", got)
	}
}
