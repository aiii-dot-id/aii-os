package firewall

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPatternMatchesPathSegmentsNotSubstrings(t *testing.T) {
	p := DefaultPolicy()

	// Ordinary project filenames that merely contain a substrate name as a substring
	// must be allowed in the ordinary home.
	allowed := []string{
		"tsconfig.json",
		"projects/web/tsconfig.json",
		"/home/me/app/tsconfig.json",
		"/home/me/app/jsconfig.json",
		"/home/me/app/my_config.json",
		"/home/me/app/config.json.example",
		"/home/me/app/tsconfig.json-backup/notes.txt",
		"/home/me/app/my_providers.json",
		"/home/me/app/providers.json.sample",
		"/home/me/app/demo_ledger.jsonl",
		"/home/me/app/sample_aii.db",
		"/home/me/app/not_identity.sec",
		"/home/me/webapp/report=config.json",
		"report=config.json",
		"tsconfig.j\u017fon",
		"C:tsconfig.json",
	}
	for _, path := range allowed {
		if v := p.Check("read", path); !v.Allowed {
			t.Errorf("Check(read, %q) refused by %s (%s); expected allowed", path, v.Rule.ID, v.Rule.Reason)
		}
	}

	// Exact substrate filenames (any case, nested, drive-relative, or as a directory component) stay refused.
	denied := []struct {
		path string
		id   string
	}{
		{"config.json", "sub.config"},
		{"C:config.json", "sub.config"},
		{"/home/me/config.json", "sub.config"},
		{"/home/me/proj/config.json", "sub.config"},
		{"/home/me/proj/CONFIG.JSON", "sub.config"},
		{"/home/me/config.json/child.txt", "sub.config"},
		{"/home/me/tsconfig.json/config.json", "sub.config"},
		{"providers.json", "sub.providers"},
		{"/home/me/Providers.JSON", "sub.providers"},
		{"data/ledger.jsonl", "sub.ledger"},
		{"data/identity.sec", "sub.key"},
		{"data/aii.db", "sub.db"},
	}
	for _, tc := range denied {
		v := p.Check("read", tc.path)
		if v.Allowed || v.Rule == nil || v.Rule.ID != tc.id {
			t.Errorf("Check(read, %q) = (allowed=%v, rule=%v), want denied by %s", tc.path, v.Allowed, v.Rule, tc.id)
		}
	}

	// Folded-only alias of tsconfig.json must not trip sub.config even when absent on disk,
	// while a real folded-only alias of config.json still refuses.
	dir := t.TempDir()
	if v := p.Check("write", filepath.Join(dir, "tsconfig.j\u017fon")); !v.Allowed {
		t.Errorf("folded-only tsconfig.j\u017fon refused by %+v", v)
	}
	if v := p.Check("write", filepath.Join(dir, "config.j\u017fon")); v.Allowed || v.Rule == nil || v.Rule.ID != "sub.config" {
		t.Errorf("folded-only config.j\u017fon not refused by sub.config: %+v", v)
	}
	realCfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(realCfg, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v := p.Check("read", realCfg); v.Allowed || v.Rule == nil || v.Rule.ID != "sub.config" {
		t.Errorf("real config.json not refused by sub.config: %+v", v)
	}
}
