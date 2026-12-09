package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func n25r2Outside(t *testing.T) (string, *Config) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	cfg := defaultConfig()
	cfg.Tools.CWD = filepath.Join(root, "home")
	cfg.SourcePath = filepath.Join(root, "named", ConfigFileName)
	cfg.Identity = IdentityConfig{KeyPath: filepath.Join(root, "data", "identity.sec"), LedgerPath: filepath.Join(root, "data", "ledger.jsonl"), DBPath: filepath.Join(root, "data", "aii.db")}
	cfg.Machine.Dir = filepath.Join(root, "machine")
	for _, dir := range []string{"home", "named", "data"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	for name, body := range map[string]string{ConfigFileName: "{}\n", ProvidersFileName: `{"providers":[]}` + "\n"} {
		if err := os.WriteFile(filepath.Join(root, "named", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, cfg
}

func TestN25R2PrintTheIdentitysListOfPlaces(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "slot")
	data := filepath.Join(home, "data")
	for _, dir := range []string{data, filepath.Join(home, ConfigDirName)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{KeyPath: filepath.Join(data, "identity.sec"), LedgerPath: filepath.Join(data, "ledger.jsonl"), DBPath: filepath.Join(data, "aii.db")}
	cfg.Tools.CWD = home
	cfg.SourcePath = filepath.Join(home, ConfigDirName, ConfigFileName)
	cfg.Machine.Dir = filepath.Join(base, "machine")
	a := New(cfg)
	a.applySubstrate(a.configSnapshot)
	floor := a.ring5Policy.LocalFloor()
	if strings.TrimSpace(floor) == "" {
		t.Fatal("FIXTURE: the policy renders no floor")
	}
	n := 0
	for _, line := range strings.Split(floor, "\n") {
		if strings.HasPrefix(line, "- **") {
			n++
			t.Logf("N25_PLACES platform=%s %s", runtime.GOOS, line)
		}
	}
	t.Logf("N25_PLACES_COUNT platform=%s lines=%d", runtime.GOOS, n)
}

func TestN25R2TheKeptMemoryPredicateAnswersForAConfigurationNamedOutsideTheHome(t *testing.T) {
	root, cfg := n25r2Outside(t)
	kept, err := agentMemoryKept(*cfg, cfg.Tools.CWD)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		rel  string
		want bool
	}{
		{"named/config.json", true},
		{"named/providers.json", true},
		{"named/config.json.before-update", true},
		{"named/providers.json.rolled-back", true},
		{"named/.config.json.tmp-1234567890", true},
		{"named/.providers.json.tmp-1234567890", true},
		{"named/.config.json.tmp", false},
		{"named/.other.json.tmp-1234567890", false},
		{"named/notes.md", false},
		{"named", false},
		{"home/.config.json.tmp-1234567890", true},
		{"home/notes.md", true},
	} {
		got := kept(filepath.Join(root, filepath.FromSlash(c.rel)))
		t.Logf("N25_KEPT platform=%s path=%s kept=%v", runtime.GOOS, c.rel, got)
		if got != c.want {
			t.Errorf("N25 r2 point 10: the kept-memory predicate answers %v for %s, want %v", got, c.rel, c.want)
		}
	}
}

func TestN25R2TheNativePlacesCarryTheStagingStemsOfAConfigurationNamedOutsideTheHome(t *testing.T) {
	root, cfg := n25r2Outside(t)
	a := &App{cfg: cfg}
	opts, err := a.buildPluginOptions(newAdmissionStore(t, t.TempDir()), tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if opts.NativePlaces == nil {
		t.Fatal("FIXTURE: native activation received no places")
	}
	rules, err := opts.NativePlaces()
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	stems := map[string]bool{}
	for _, r := range rules {
		if !strings.HasPrefix(r.ID, "sub.config") && r.ID != "sub.providers" {
			continue
		}
		b, err := json.Marshal(struct {
			ID, Kind, Path, Shown string
			Stem, Enforced        bool
			ReadOpen, NativeReads bool
			Except                int
		}{r.ID, string(r.Kind), filepath.ToSlash(strings.ReplaceAll(r.Path, root, "$ROOT")), r.Shown, r.Stem, r.Enforced, r.ReadOpen, r.NativeReads, len(r.Except)})
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, string(b))
		if r.Stem {
			stems[r.ID+" "+strings.TrimPrefix(filepath.ToSlash(strings.ReplaceAll(r.Path, root, "")), "/")] = true
		}
		if r.ID == configDirectoryLabel {
			t.Errorf("N25 r2 point 10: a configuration named outside the home made its folder a native place: %s", b)
		}
	}
	sort.Strings(rows)
	for _, row := range rows {
		t.Logf("N25_NATIVE platform=%s %s", runtime.GOOS, row)
	}
	t.Logf("N25_NATIVE_COUNT platform=%s all=%d configuration=%d", runtime.GOOS, len(rules), len(rows))
	for _, want := range []string{
		"sub.config " + strings.TrimPrefix(filepath.ToSlash(strings.ReplaceAll(firewall.StemPath(filepath.Join(root, "named", ".config.json.tmp-")), root, "")), "/"),
		"sub.providers " + strings.TrimPrefix(filepath.ToSlash(strings.ReplaceAll(firewall.StemPath(filepath.Join(root, "named", ".providers.json.tmp-")), root, "")), "/"),
	} {
		if !stems[want] {
			t.Errorf("N25 r2 point 10: the native places carry no stem rule %q (stems: %v)", want, stems)
		}
	}
}
