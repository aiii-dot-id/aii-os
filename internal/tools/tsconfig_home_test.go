package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrdinaryHomeAllowsTsconfigWhileRefusingSubstrateConfig(t *testing.T) {
	home := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	proj := filepath.Join(home, "webapp")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	tsconfig := filepath.Join(proj, "tsconfig.json")
	if err := os.WriteFile(tsconfig, []byte(`{"compilerOptions":{"strict":true}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eqNested := filepath.Join(proj, "report=config.json")
	if err := os.WriteFile(eqNested, []byte(`{"report":"ok"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eqBare := filepath.Join(home, "report=config.json")
	if err := os.WriteFile(eqBare, []byte(`{"report":"root"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	realCfg := filepath.Join(home, "config.json")
	if err := os.WriteFile(realCfg, []byte(`{"secret":"keep"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	realProv := filepath.Join(home, "providers.json")
	if err := os.WriteFile(realProv, []byte(`{"api_key":"secret"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := NewRegistry(home, nil, Timeouts{})

	// Read tsconfig.json inside ordinary home -> MUST succeed.
	res, err := r.Execute(t.Context(), "read", map[string]any{"file_path": "webapp/tsconfig.json"})
	if err != nil || res.Refused || !strings.Contains(res.Output, `"strict":true`) {
		t.Fatalf("read webapp/tsconfig.json failed: res=%+v err=%v", res, err)
	}

	// Paired direct read and shell wall checks on harmless filenames containing '='.
	for _, tc := range []struct {
		path string
		want string
		cmds []string
	}{
		{
			path: "webapp/report=config.json",
			want: `"report":"ok"`,
			cmds: []string{
				"cat webapp/report=config.json",
				"cat ./webapp/report=config.json",
				"cat --file=webapp/report=config.json",
				"cat webapp/report=config.json | wc -l",
				"dd if=webapp/report=config.json",
			},
		},
		{
			path: "report=config.json",
			want: `"report":"root"`,
			cmds: []string{
				"cat report=config.json",
				"cat report=config.json | wc -l",
			},
		},
	} {
		res, err = r.Execute(t.Context(), "read", map[string]any{"file_path": tc.path})
		if err != nil || res.Refused || !strings.Contains(res.Output, tc.want) {
			t.Fatalf("read %s failed: res=%+v err=%v", tc.path, res, err)
		}
		for _, cmd := range tc.cmds {
			if why := r.shellRefusal(cmd); why != "" {
				t.Fatalf("shellRefusal(%q) unexpectedly refused harmless file %s: %s", cmd, tc.path, why)
			}
		}
	}

	// Edit tsconfig.json inside ordinary home -> MUST succeed.
	res, err = r.Execute(t.Context(), "edit", map[string]any{
		"file_path":  "webapp/tsconfig.json",
		"old_string": `"strict":true`,
		"new_string": `"strict":false`,
	})
	if err != nil || res.Refused {
		t.Fatalf("edit webapp/tsconfig.json failed: res=%+v err=%v", res, err)
	}

	// Write a new jsconfig.json inside ordinary home -> MUST succeed.
	res, err = r.Execute(t.Context(), "write", map[string]any{
		"file_path": "webapp/jsconfig.json",
		"content":   `{"compilerOptions":{"checkJs":true}}` + "\n",
	})
	if err != nil || res.Refused {
		t.Fatalf("write webapp/jsconfig.json failed: res=%+v err=%v", res, err)
	}

	// ls and grep inside ordinary home -> MUST see tsconfig.json/jsconfig.json/report=config.json and hide config.json.
	res, err = r.Execute(t.Context(), "ls", map[string]any{"path": "webapp"})
	if err != nil || res.Refused || !strings.Contains(res.Output, "tsconfig.json") || !strings.Contains(res.Output, "jsconfig.json") || !strings.Contains(res.Output, "report=config.json") {
		t.Fatalf("ls webapp omitted expected ordinary files: res=%+v err=%v", res, err)
	}
	res, err = r.Execute(t.Context(), "ls", map[string]any{"path": "."})
	if err != nil || res.Refused || !strings.Contains(res.Output, "report=config.json") {
		t.Fatalf("ls home omitted report=config.json: res=%+v err=%v", res, err)
	}
	for _, line := range strings.Split(res.Output, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && (fields[len(fields)-1] == "config.json" || fields[len(fields)-1] == "providers.json") {
			t.Fatalf("ls home leaked substrate file: %q", line)
		}
	}
	res, err = r.Execute(t.Context(), "grep", map[string]any{"pattern": "compilerOptions", "path": "webapp"})
	if err != nil || res.Refused || !strings.Contains(res.Output, "tsconfig.json") {
		t.Fatalf("grep webapp omitted tsconfig.json: res=%+v err=%v", res, err)
	}
	res, err = r.Execute(t.Context(), "grep", map[string]any{"pattern": "keep", "path": "."})
	if err != nil || strings.Contains(res.Output, "config.json") {
		t.Fatalf("grep home leaked config.json: res=%+v err=%v", res, err)
	}

	// Shell wall inside ordinary home -> allows tsconfig.json (including --project=tsconfig.json).
	for _, cmd := range []string{
		"cat webapp/tsconfig.json",
		"echo --project=webapp/tsconfig.json",
	} {
		if why := r.shellRefusal(cmd); why != "" {
			t.Fatalf("shellRefusal(%q) unexpectedly refused: %s", cmd, why)
		}
	}

	// Actual operator config.json and providers.json in ordinary home MUST stay refused across tools and shell.
	res, err = r.Execute(t.Context(), "read", map[string]any{"file_path": "config.json"})
	if err != nil || !res.Refused || !strings.Contains(res.Error, "sub.config") {
		t.Fatalf("read config.json not refused by sub.config: res=%+v err=%v", res, err)
	}
	res, err = r.Execute(t.Context(), "write", map[string]any{"file_path": "webapp/config.json", "content": "{}"})
	if err != nil || !res.Refused || !strings.Contains(res.Error, "sub.config") {
		t.Fatalf("write webapp/config.json not refused by sub.config: res=%+v err=%v", res, err)
	}
	res, err = r.Execute(t.Context(), "read", map[string]any{"file_path": "providers.json"})
	if err != nil || !res.Refused || !strings.Contains(res.Error, "sub.providers") {
		t.Fatalf("read providers.json not refused by sub.providers: res=%+v err=%v", res, err)
	}
	for _, cmd := range []string{
		"cat config.json",
		"cat ./config.json",
		"cat providers.json",
		"p=providers.json; cat $p",
		"p=config.json cat",
		"export p=config.json",
		"env F=providers.json cat",
		"dd if=providers.json",
		"cat --file=config.json",
		"cat -f=config.json",
	} {
		if why := r.shellRefusal(cmd); why == "" {
			t.Fatalf("shellRefusal(%q) unexpectedly allowed substrate access", cmd)
		}
	}
}
