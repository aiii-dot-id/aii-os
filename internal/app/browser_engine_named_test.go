package app

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

type appRecordingTB struct {
	testing.TB
	fatalMsg string
	skipMsg  string
	logs     []string
}

func (r *appRecordingTB) Helper() {}

func (r *appRecordingTB) Log(args ...any) {
	r.logs = append(r.logs, fmt.Sprint(args...))
}

func (r *appRecordingTB) Fatalf(format string, args ...any) {
	r.fatalMsg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (r *appRecordingTB) Skip(args ...any) {
	r.skipMsg = fmt.Sprint(args...)
	runtime.Goexit()
}

func runAppRecordingTB(t *testing.T, fn func(testing.TB)) (fatalMsg, skipMsg string, logs []string) {
	t.Helper()
	rec := &appRecordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(rec)
	}()
	<-done
	return rec.fatalMsg, rec.skipMsg, rec.logs
}

func TestResolveChromeNamedMustResolve(t *testing.T) {
	t.Run("unset_and_missing_skips_without_error", func(t *testing.T) {
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChromeWith(tb, "", func(string) (string, []string) {
				return "", []string{"stub-blink-path"}
			})
		})
		if fatalMsg != "" || !strings.Contains(skipMsg, "stub-blink-path") {
			t.Fatalf("got fatal=%q skip=%q, want skip carrying looked reason", fatalMsg, skipMsg)
		}
	})

	t.Run("other_known_engine_excludes_chrome_without_error", func(t *testing.T) {
		called := false
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChromeWith(tb, browsertest.WebKit, func(string) (string, []string) {
				called = true
				return "/stub/browser", nil
			})
		})
		if called || fatalMsg != "" || !strings.Contains(skipMsg, "not among AII_BROWSER_ENGINES") {
			t.Fatalf("got called=%v fatal=%q skip=%q, want clean skip without Find", called, fatalMsg, skipMsg)
		}
	})

	t.Run("named_chrome_missing_fails_with_resolver_reason", func(t *testing.T) {
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChromeWith(tb, "blink-chrome,gecko-firefox", func(string) (string, []string) {
				return "", []string{"stub-path-a", "stub-path-b"}
			})
		})
		if skipMsg != "" {
			t.Fatalf("needChromeWith skipped instead of failing: %q", skipMsg)
		}
		for _, want := range []string{"AII_BROWSER_ENGINES", browsertest.Chrome, "stub-path-a", "stub-path-b"} {
			if !strings.Contains(fatalMsg, want) {
				t.Errorf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("unknown_engine_fails_loudly", func(t *testing.T) {
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChromeWith(tb, "not-a-known-engine", func(string) (string, []string) {
				return "/stub/browser", nil
			})
		})
		if skipMsg != "" {
			t.Fatalf("needChromeWith skipped instead of failing: %q", skipMsg)
		}
		for _, want := range []string{"not-a-known-engine", "unknown browser engine", browsertest.Chrome} {
			if !strings.Contains(fatalMsg, want) {
				t.Errorf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("named_chrome_found_returns_bin", func(t *testing.T) {
		bin, why, err := resolveChromeOrErr(browsertest.Chrome, func(string) (string, []string) {
			return "/stub/browser", []string{"stub-path-a"}
		})
		if err != nil || why != "" || bin != "/stub/browser" {
			t.Fatalf("got (%q, %q, %v), want (/stub/browser, '', nil)", bin, why, err)
		}
	})

	t.Run("named_edge_missing_fails_with_resolver_reason", func(t *testing.T) {
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChromeWith(tb, browsertest.Edge, func(string) (string, []string) {
				return "", []string{"stub-edge-a", "stub-edge-b"}
			})
		})
		if skipMsg != "" {
			t.Fatalf("needChromeWith skipped instead of failing: %q", skipMsg)
		}
		for _, want := range []string{"AII_BROWSER_ENGINES", browsertest.Edge, "stub-edge-a", "stub-edge-b"} {
			if !strings.Contains(fatalMsg, want) {
				t.Errorf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("named_edge_found_returns_bin", func(t *testing.T) {
		bin, why, err := resolveChromeOrErr(browsertest.Edge, func(name string) (string, []string) {
			if name == browsertest.Edge {
				return "/stub/edge", []string{"stub-edge-a"}
			}
			return "", []string{"stub-other"}
		})
		if err != nil || why != "" || bin != "/stub/edge" {
			t.Fatalf("got (%q, %q, %v), want (/stub/edge, '', nil)", bin, why, err)
		}
	})

	t.Run("unset_falls_back_from_missing_chrome_to_edge", func(t *testing.T) {
		bin, why, err := resolveChromeOrErr("", func(name string) (string, []string) {
			if name == browsertest.Edge {
				return "/stub/edge", nil
			}
			return "", []string{"stub-chrome-missing"}
		})
		if err != nil || why != "" || bin != "/stub/edge" {
			t.Fatalf("got (%q, %q, %v), want (/stub/edge, '', nil)", bin, why, err)
		}
	})
}

func TestNeedChromeFailsWhenNamedChromeMissing(t *testing.T) {
	t.Run("unknown_engine_fails_via_needChrome", func(t *testing.T) {
		t.Setenv("AII_BROWSER_ENGINES", "not-a-known-engine")
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChrome(tb)
		})
		if skipMsg != "" {
			t.Fatalf("unexpected skip: %q", skipMsg)
		}
		for _, want := range []string{"not-a-known-engine", "unknown browser engine"} {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("excluded_chrome_skips_cleanly", func(t *testing.T) {
		t.Setenv("AII_BROWSER_ENGINES", browsertest.WebKit)
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChrome(tb)
		})
		if fatalMsg != "" {
			t.Fatalf("unexpected fatal: %q", fatalMsg)
		}
		if !strings.Contains(skipMsg, "not among AII_BROWSER_ENGINES") {
			t.Fatalf("unexpected skip: %q", skipMsg)
		}
	})

	t.Run("named_chrome_missing_fails_with_real_reason", func(t *testing.T) {
		empty := t.TempDir()
		t.Setenv("PATH", empty)
		t.Setenv("HOME", empty)
		t.Setenv("AII_BROWSER_ENGINES", browsertest.Chrome)
		existing, looked := browsertest.Find(browsertest.Chrome)
		if existing != "" {
			t.Skipf("system Chrome bundle %q still resolves outside PATH/HOME; injected missing-Chrome path is exercised by TestResolveChromeNamedMustResolve", existing)
		}
		if len(looked) == 0 {
			t.Fatal("control: browsertest.Find(Chrome) returned empty looked slice")
		}
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_ = needChrome(tb)
		})
		if skipMsg != "" {
			t.Fatalf("needChrome skipped instead of failing: %q", skipMsg)
		}
		for _, want := range append([]string{"AII_BROWSER_ENGINES", browsertest.Chrome, "did not resolve ("}, looked...) {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})
}
