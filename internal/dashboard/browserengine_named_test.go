//go:build !windows

package dashboard

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

type recordingTB struct {
	testing.TB
	fatalMsg string
	skipMsg  string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.fatalMsg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (r *recordingTB) Skip(args ...any) {
	r.skipMsg = fmt.Sprint(args...)
	runtime.Goexit()
}

func runRecordingTB(t *testing.T, fn func(testing.TB)) (fatalMsg, skipMsg string) {
	t.Helper()
	rec := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(rec)
	}()
	<-done
	return rec.fatalMsg, rec.skipMsg
}

func makeFakeWebKitEnv(t *testing.T) (binDir, pwDir string) {
	t.Helper()
	binDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pwDir = t.TempDir()
	coreDir := filepath.Join(pwDir, "node_modules", "playwright-core")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "package.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	browserDir := filepath.Join(pwDir, "browsers", "webkit-stub")
	if err := os.MkdirAll(browserDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(browserDir, "INSTALLATION_COMPLETE"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return binDir, pwDir
}

func TestResolveEnginesNamedMustResolve(t *testing.T) {
	t.Run("browser_engines_table_matches_browsertest_known", func(t *testing.T) {
		known := browsertest.KnownEngines()
		if len(browserEngines) != len(known) {
			t.Fatalf("browserEngines has %d entries, browsertest.KnownEngines has %d", len(browserEngines), len(known))
		}
		for i, name := range known {
			if browserEngines[i].name != name {
				t.Fatalf("browserEngines[%d].name = %q, want %q", i, browserEngines[i].name, name)
			}
		}
	})

	t.Run("unset_or_blank_omits_missing_engines_without_error", func(t *testing.T) {
		for _, raw := range []string{"", " ", ",", " , , "} {
			found, err := resolveEnginesOrErr(raw, func(name string) (string, []string) {
				if name == browsertest.Chrome {
					return "/stub/blink-chrome", []string{"stub-blink-path"}
				}
				return "", []string{name + " missing"}
			})
			if err != nil {
				t.Fatalf("raw=%q returned unexpected error: %v", raw, err)
			}
			if len(found) != 1 || found[0].engine.name != browsertest.Chrome || found[0].path != "/stub/blink-chrome" {
				t.Fatalf("raw=%q got %+v, want single blink-chrome", raw, found)
			}
			none, err := resolveEnginesOrErr(raw, func(name string) (string, []string) {
				return "", []string{name + " missing"}
			})
			if err != nil || len(none) != 0 {
				t.Fatalf("raw=%q with none installed: got (%v, %v), want (nil, nil)", raw, none, err)
			}
		}
	})

	t.Run("named_all_resolved_deduplicates_and_only_probes_named", func(t *testing.T) {
		var probed []string
		found, err := resolveEnginesOrErr(" webkit-playwright , blink-chrome, blink-chrome , ", func(name string) (string, []string) {
			probed = append(probed, name)
			return "/stub/" + name, []string{name + " ok"}
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(probed) != 2 || probed[0] != browsertest.WebKit || probed[1] != browsertest.Chrome {
			t.Fatalf("probed = %v, want [%s %s]", probed, browsertest.WebKit, browsertest.Chrome)
		}
		if len(found) != 2 || found[0].engine.name != browsertest.Chrome || found[1].engine.name != browsertest.WebKit {
			t.Fatalf("found = %+v, want canonical order [blink-chrome, webkit-playwright]", found)
		}
	})

	t.Run("named_webkit_missing_fails_with_resolver_reason", func(t *testing.T) {
		const wantReason = "AII_PLAYWRIGHT_DIR unset (a folder with node_modules/playwright-core and browsers/webkit-*)"
		fatalMsg, skipMsg := runRecordingTB(t, func(tb testing.TB) {
			_ = resolveEnginesWith(tb, "blink-chrome,gecko-firefox,webkit-playwright", func(name string) (string, []string) {
				if name == browsertest.WebKit {
					return "", []string{wantReason}
				}
				return "/stub/" + name, []string{name + " stub-path"}
			})
		})
		if skipMsg != "" {
			t.Fatalf("resolveEnginesWith skipped instead of failing: %q", skipMsg)
		}
		for _, want := range []string{"AII_BROWSER_ENGINES", browsertest.WebKit, wantReason} {
			if !strings.Contains(fatalMsg, want) {
				t.Errorf("Fatalf message %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("named_chrome_missing_fails_via_resolveEnginesWith_everywhere", func(t *testing.T) {
		fatalMsg, skipMsg := runRecordingTB(t, func(tb testing.TB) {
			_ = resolveEnginesWith(tb, browsertest.Chrome, func(string) (string, []string) {
				return "", []string{"stub-path-1", "stub-path-2"}
			})
		})
		if skipMsg != "" {
			t.Fatalf("resolveEnginesWith skipped instead of failing: %q", skipMsg)
		}
		for _, want := range []string{"AII_BROWSER_ENGINES", browsertest.Chrome, "stub-path-1", "stub-path-2"} {
			if !strings.Contains(fatalMsg, want) {
				t.Errorf("Fatalf message %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("named_single_missing_reports_every_looked_location", func(t *testing.T) {
		found, err := resolveEnginesOrErr(browsertest.Firefox, func(name string) (string, []string) {
			return "", []string{"stub-gecko-path-1", "stub-gecko-path-2", "/stub/install/gecko-bin"}
		})
		if err == nil || len(found) != 0 {
			t.Fatalf("expected error, got found=%+v err=%v", found, err)
		}
		msg := err.Error()
		for _, want := range []string{browsertest.Firefox, "stub-gecko-path-1", "stub-gecko-path-2", "/stub/install/gecko-bin"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
	})

	t.Run("named_unknown_engine_fails_loudly", func(t *testing.T) {
		for _, tc := range []struct {
			raw  string
			want string
		}{
			{"blink-chrome,webkit", "webkit"},
			{"BLINK-CHROME", "BLINK-CHROME"},
		} {
			found, err := resolveEnginesOrErr(tc.raw, func(name string) (string, []string) {
				return "/stub/" + name, []string{name + " stub-path"}
			})
			if err == nil || len(found) != 0 {
				t.Fatalf("raw=%q expected unknown-engine error, got found=%+v err=%v", tc.raw, found, err)
			}
			msg := err.Error()
			for _, want := range []string{tc.want, "unknown browser engine", browsertest.WebKit} {
				if !strings.Contains(msg, want) {
					t.Errorf("raw=%q error %q missing %q", tc.raw, msg, want)
				}
			}
		}
	})

	t.Run("multiple_unresolved_and_unknown_engines_all_reported", func(t *testing.T) {
		_, err := resolveEnginesOrErr("webkit-playwright,bogus-engine,gecko-firefox", func(name string) (string, []string) {
			if name == browsertest.WebKit {
				return "", []string{"node on PATH"}
			}
			return "", []string{"stub-gecko-loc"}
		})
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		for _, want := range []string{browsertest.WebKit, "node on PATH", "bogus-engine", "unknown browser engine", browsertest.Firefox, "stub-gecko-loc"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
	})

	t.Run("empty_looked_fallback_still_fails_loudly", func(t *testing.T) {
		_, err := resolveEnginesOrErr(browsertest.Edge, func(string) (string, []string) {
			return "", nil
		})
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), browsertest.Edge) || !strings.Contains(err.Error(), "resolver returned no search locations") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestResolveEnginesFailsWithRealResolverReason(t *testing.T) {
	t.Run("webkit_unset_playwright_dir_fails_with_real_reason", func(t *testing.T) {
		t.Setenv("AII_PLAYWRIGHT_DIR", "")
		t.Setenv("AII_BROWSER_ENGINES", browsertest.WebKit)
		fatalMsg, skipMsg := runRecordingTB(t, func(tb testing.TB) {
			_ = resolveEngines(tb)
		})
		if skipMsg != "" {
			t.Fatalf("resolveEngines skipped instead of failing: %q", skipMsg)
		}
		for _, want := range []string{"AII_BROWSER_ENGINES", browsertest.WebKit, "AII_PLAYWRIGHT_DIR unset"} {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf message %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("webkit_missing_playwright_core_fails_with_path_reason", func(t *testing.T) {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		pwDir := t.TempDir()
		t.Setenv("PATH", bin)
		t.Setenv("AII_PLAYWRIGHT_DIR", pwDir)
		t.Setenv("AII_BROWSER_ENGINES", browsertest.WebKit)
		fatalMsg, _ := runRecordingTB(t, func(tb testing.TB) {
			_ = resolveEngines(tb)
		})
		wantCore := filepath.Join(pwDir, "node_modules", "playwright-core", "package.json")
		for _, want := range []string{browsertest.WebKit, "node on PATH", wantCore} {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf message %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("mixed_installed_and_missing_named_engine_still_fails", func(t *testing.T) {
		binDir, pwDir := makeFakeWebKitEnv(t)
		empty := t.TempDir()
		t.Setenv("PATH", binDir)
		t.Setenv("HOME", empty)
		t.Setenv("AII_PLAYWRIGHT_DIR", pwDir)
		wkPath, _ := browsertest.Find(browsertest.WebKit)
		if wkPath == "" {
			t.Fatal("control: fake WebKit environment did not resolve through browsertest.Find")
		}
		var missingEng string
		var missingLooked []string
		for _, cand := range []string{browsertest.Edge, browsertest.Firefox, browsertest.Chrome} {
			if p, looked := browsertest.Find(cand); p == "" {
				missingEng = cand
				missingLooked = looked
				break
			}
		}
		if missingEng == "" {
			t.Skip("every non-WebKit system bundle resolved outside PATH/HOME; injected mixed-engine failure is exercised by TestResolveEnginesNamedMustResolve")
		}
		if len(missingLooked) == 0 {
			t.Fatalf("control: browsertest.Find(%q) returned empty looked slice", missingEng)
		}
		t.Setenv("AII_BROWSER_ENGINES", browsertest.WebKit+","+missingEng)
		fatalMsg, skipMsg := runRecordingTB(t, func(tb testing.TB) {
			_ = resolveEngines(tb)
		})
		if skipMsg != "" {
			t.Fatalf("resolveEngines skipped instead of failing: %q", skipMsg)
		}
		for _, want := range append([]string{"AII_BROWSER_ENGINES", missingEng, "did not resolve ("}, missingLooked...) {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf message %q missing %q", fatalMsg, want)
			}
		}
		if strings.Contains(fatalMsg, browsertest.WebKit+": did not resolve") {
			t.Fatalf("resolved webkit-playwright should not be reported unresolved: %q", fatalMsg)
		}
	})

	t.Run("named_chrome_missing_on_empty_path_fails_with_real_reason", func(t *testing.T) {
		empty := t.TempDir()
		t.Setenv("PATH", empty)
		t.Setenv("HOME", empty)
		t.Setenv("AII_BROWSER_ENGINES", browsertest.Chrome)
		existing, looked := browsertest.Find(browsertest.Chrome)
		if existing != "" {
			t.Skipf("system Chrome bundle %q still resolves outside PATH/HOME; injected missing-Chrome path is exercised by TestResolveEnginesNamedMustResolve", existing)
		}
		if len(looked) == 0 {
			t.Fatal("control: browsertest.Find(Chrome) returned empty looked slice")
		}
		fatalMsg, skipMsg := runRecordingTB(t, func(tb testing.TB) {
			_ = resolveEngines(tb)
		})
		if skipMsg != "" {
			t.Fatalf("resolveEngines skipped instead of failing: %q", skipMsg)
		}
		for _, want := range append([]string{"AII_BROWSER_ENGINES", browsertest.Chrome, "did not resolve ("}, looked...) {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf message %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("unknown_named_engine_fails_via_resolveEngines", func(t *testing.T) {
		t.Setenv("AII_BROWSER_ENGINES", "not-a-real-engine")
		fatalMsg, _ := runRecordingTB(t, func(tb testing.TB) {
			_ = resolveEngines(tb)
		})
		for _, want := range []string{"not-a-real-engine", "unknown browser engine"} {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf message %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("unset_selector_does_not_fail_when_webkit_missing", func(t *testing.T) {
		empty := t.TempDir()
		t.Setenv("PATH", empty)
		t.Setenv("HOME", empty)
		t.Setenv("AII_PLAYWRIGHT_DIR", "")
		t.Setenv("AII_BROWSER_ENGINES", "")
		var gotNoWK []resolvedEngine
		fatalMsg, skipMsg := runRecordingTB(t, func(tb testing.TB) {
			gotNoWK = resolveEngines(tb)
		})
		if fatalMsg != "" || skipMsg != "" {
			t.Fatalf("unset AII_BROWSER_ENGINES with missing WebKit must not fail/skip; fatal=%q skip=%q", fatalMsg, skipMsg)
		}
		for _, e := range gotNoWK {
			if e.engine.name == browsertest.WebKit {
				t.Fatalf("unexpected webkit resolution with empty AII_PLAYWRIGHT_DIR: %+v", gotNoWK)
			}
		}

		binDir, pwDir := makeFakeWebKitEnv(t)
		t.Setenv("PATH", binDir)
		t.Setenv("AII_PLAYWRIGHT_DIR", pwDir)
		wantWK, _ := browsertest.Find(browsertest.WebKit)
		if wantWK == "" {
			t.Fatal("control: fake WebKit environment did not resolve")
		}
		var gotWithWK []resolvedEngine
		fatalMsg, skipMsg = runRecordingTB(t, func(tb testing.TB) {
			gotWithWK = resolveEngines(tb)
		})
		if fatalMsg != "" || skipMsg != "" {
			t.Fatalf("unset AII_BROWSER_ENGINES with installed WebKit and missing peers must not fail/skip; fatal=%q skip=%q", fatalMsg, skipMsg)
		}
		foundWK := false
		for _, e := range gotWithWK {
			if e.engine.name == browsertest.WebKit && e.path == wantWK {
				foundWK = true
			}
		}
		if !foundWK {
			t.Fatalf("expected webkit-playwright=%q in %+v", wantWK, gotWithWK)
		}
	})
}
