package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestGrepAndLsRefuseOpenedTargetPastGate(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	put := func(root, body string, parts ...string) string {
		t.Helper()
		p := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	key := put(home, "INSIDE_KEY_SECRET\n", "data", "identity.sec")
	exceptFile := put(home, "EXCEPT_OK\n", "data", "ui-layout.json")
	config := put(home, "KEPT_CONFIG_SECRET\n", "config.json")
	logFile := put(home, "READOPEN_LOG_OK\n", "logs", "aii.log")
	one := put(home, "PLAIN_ONE_OK\n", "notes", "one.txt")
	pairA := put(home, "PAIR_OK\n", "notes", "pair-a.txt")
	pairB := filepath.Join(home, "notes", "pair-b.txt")
	haveHardLinks := os.Link(pairA, pairB) == nil
	outsideSecret := put(outside, "OUTSIDE_SANDBOX_SECRET\n", "secret.txt")
	_ = outsideSecret

	escapeLink := filepath.Join(home, "notes", "escape")
	haveSymlinks := os.Symlink(outside, escapeLink) == nil

	policy := firewall.DefaultPolicy()
	places := stockPlaces(home, filepath.Join(home, "conf", "settings"))
	places = append(places,
		&firewall.Rule{
			ID: "sub.data.except", Kind: firewall.KindSubstrate,
			Path: filepath.Join(home, "data"), Except: []string{exceptFile},
			Reason: "kept", Enforced: true,
		},
		&firewall.Rule{
			ID: "sub.logs", Kind: firewall.KindSubstrate,
			Path: filepath.Join(home, "logs"), ReadOpen: true,
			Reason: "logs", Enforced: true,
		},
	)

	filtered := make([]*firewall.Rule, 0, len(places))
	for _, p := range places {
		if p.ID == "sub.data" {
			continue
		}
		filtered = append(filtered, p)
	}
	policy.SetPlaces(filtered)

	r := NewRegistry(home, policy, Timeouts{})
	grepTool, ok := r.Get("grep")
	if !ok {
		t.Fatal("missing grep tool")
	}
	lsTool, ok := r.Get("ls")
	if !ok {
		t.Fatal("missing ls tool")
	}
	ctx := context.Background()

	if haveSymlinks {
		res, err := grepTool.Execute(ctx, map[string]any{
			"pattern": "OUTSIDE_SANDBOX_SECRET",
			"path":    filepath.Join(escapeLink, "secret.txt"),
		})
		if err != nil || !res.Refused || res.ReasonCode != ReasonPathRefused || strings.Contains(res.Output, "OUTSIDE_SANDBOX_SECRET") {
			t.Errorf("grep past gate on outside-sandbox file must refuse through opened handle, leaking nothing: res=%+v err=%v", res, err)
		}

		res, err = lsTool.Execute(ctx, map[string]any{"path": escapeLink})
		if err != nil || !res.Refused || res.ReasonCode != ReasonPathRefused || strings.Contains(res.Output, "secret.txt") {
			t.Errorf("ls past gate on outside-sandbox symlink must refuse through opened handle, listing nothing: res=%+v err=%v", res, err)
		}
	}

	res, err := lsTool.Execute(ctx, map[string]any{"path": filepath.Join(home, "data")})
	if err != nil || !res.Refused || res.ReasonCode != ReasonPathRefused || res.Output != "" {
		t.Errorf("ls past gate on kept dir must refuse through opened handle with empty output: res=%+v err=%v", res, err)
	}

	if haveHardLinks {
		for kept, secret := range map[string]string{key: "INSIDE_KEY_SECRET", config: "KEPT_CONFIG_SECRET"} {
			second := filepath.Join(home, "notes", "second-"+filepath.Base(kept))
			if err := os.Link(kept, second); err != nil {
				t.Fatal(err)
			}
			gres, gerr := grepTool.Execute(ctx, map[string]any{"pattern": secret, "path": second})
			if gerr != nil || !gres.Refused || gres.ReasonCode != ReasonPathRefused || strings.Contains(gres.Output, secret) {
				t.Errorf("grep past gate on hard link to %s must refuse through handle: res=%+v err=%v", filepath.Base(kept), gres, gerr)
			}
			lres, lerr := lsTool.Execute(ctx, map[string]any{"path": second})
			if lerr != nil || !lres.Refused || lres.ReasonCode != ReasonPathRefused || lres.Output != "" {
				t.Errorf("ls past gate on hard link to %s must refuse through handle: res=%+v err=%v", filepath.Base(kept), lres, lerr)
			}
		}
	}

	for _, tc := range []struct {
		path, pat string
	}{
		{one, "PLAIN_ONE_OK"},
		{exceptFile, "EXCEPT_OK"},
		{logFile, "READOPEN_LOG_OK"},
	} {
		gres, gerr := grepTool.Execute(ctx, map[string]any{"pattern": tc.pat, "path": tc.path})
		if gerr != nil || gres.Refused || gres.Error != "" || !strings.Contains(gres.Output, tc.pat) {
			t.Errorf("positive grep %s failed: res=%+v err=%v", tc.path, gres, gerr)
		}
		lres, lerr := lsTool.Execute(ctx, map[string]any{"path": tc.path})
		if lerr != nil || lres.Refused || lres.Error != "" || !strings.Contains(lres.Output, filepath.Base(tc.path)) {
			t.Errorf("positive ls %s failed: res=%+v err=%v", tc.path, lres, lerr)
		}
	}
	if haveHardLinks {
		gres, gerr := grepTool.Execute(ctx, map[string]any{"pattern": "PAIR_OK", "path": pairB})
		if gerr != nil || gres.Refused || gres.Error != "" || !strings.Contains(gres.Output, "PAIR_OK") {
			t.Errorf("positive grep workspace hardlink failed: res=%+v err=%v", gres, gerr)
		}

		nres := modelCall(t, r, "ls", map[string]any{"path": filepath.Join(home, "notes")})
		if nres.Refused || nres.Error != "" {
			t.Fatalf("positive ls notes failed: %+v", nres)
		}
		for _, want := range []string{"one.txt", "pair-a.txt", "pair-b.txt"} {
			if !strings.Contains(nres.Output, want) {
				t.Errorf("ls notes missed ordinary entry %s:\n%s", want, nres.Output)
			}
		}
		for _, forbid := range []string{"second-identity.sec", "second-config.json"} {
			if strings.Contains(nres.Output, forbid) {
				t.Errorf("ls notes leaked kept hardlink %s:\n%s", forbid, nres.Output)
			}
		}
		if !strings.Contains(nres.Output, "kept by the host (on the substrate floor, or among the places the shell's wall keeps)") {
			t.Errorf("ls notes missing substrate-floor coverage note:\n%s", nres.Output)
		}
	}

	homeRes := modelCall(t, r, "grep", map[string]any{"pattern": "OK|SECRET", "path": home})
	if homeRes.Refused || homeRes.Error != "" {
		t.Fatalf("positive grep home failed: %+v", homeRes)
	}
	for _, want := range []string{"PLAIN_ONE_OK", "EXCEPT_OK", "READOPEN_LOG_OK"} {
		if !strings.Contains(homeRes.Output, want) {
			t.Errorf("grep home missed %s:\n%s", want, homeRes.Output)
		}
	}
	for _, forbid := range []string{"INSIDE_KEY_SECRET", "KEPT_CONFIG_SECRET", "OUTSIDE_SANDBOX_SECRET"} {
		if strings.Contains(homeRes.Output, forbid) {
			t.Errorf("grep home leaked %s:\n%s", forbid, homeRes.Output)
		}
	}
}
