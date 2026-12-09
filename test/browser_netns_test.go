package test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTheGateRefusesDisablingBrowserNetworkNamespaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the gate is a POSIX shell script")
	}
	for _, command := range []string{"sh", "git"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("no %s", command)
		}
	}
	root := t.TempDir()
	for _, name := range []string{"gate.sh", "gate-lock.sh", "toolchain.sh", "gate_space.py", "gate_space.json", "evidence-seal.sh"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		write(t, root, "test/"+name, string(raw))
		if err := os.Chmod(filepath.Join(root, "test", name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(t.TempDir(), "browser-ran")
	write(t, root, "test/run_race_scope.sh", "#!/bin/sh\n: > '"+marker+"'\necho 'race scope browser: PASS'\n")
	if err := os.Chmod(filepath.Join(root, "test", "run_race_scope.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
			"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init")
	git("add", ".")
	git("commit", "-m", "fixture")

	// Its own empty EVIDENCE_DIR: inside the real gate the parent's is set
	// and holds the gate's own files, and the child refused on that before
	// it reached the refusal under test.
	cmd := gateCommand(t, context.Background(), root, gateTmpParent(t), append(os.Environ(),
		"AII_GO="+goToolPath(),
		"GATE_ONLY=browser",
		"AII_BROWSER_NETNS=off",
		"EVIDENCE_DIR="+t.TempDir(),
	))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("gate.sh accepted AII_BROWSER_NETNS=off:\n%s", out)
	}
	if !strings.Contains(string(out), "AII_BROWSER_NETNS=off is refused") || !strings.Contains(string(out), "GATE_RESULT_FAIL") {
		t.Fatalf("gate.sh did not name the AII_BROWSER_NETNS=off refusal:\n%s", out)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("gate.sh ran the browser stage despite AII_BROWSER_NETNS=off")
	}
}

func TestGenesisCacheRefusesForeignOwnerAndOversizedCopy(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux unshare/chown test")
	}
	if os.Geteuid() != 0 {
		t.Skip("requires uid 0 to chown a fixture file to another account")
	}
	if exec.Command("unshare", "--net", "true").Run() != nil {
		t.Skip("kernel restricts unshare --net")
	}
	repo := repoRoot(t)
	goBin := goToolPath()

	seedPath := filepath.Join(t.TempDir(), "seed-genesis.json")
	warmCmd := exec.Command(goBin, "run", "./test/genesiscache", "-out", seedPath)
	warmCmd.Dir = repo
	if out, err := warmCmd.CombinedOutput(); err != nil {
		t.Fatalf("warm seed genesis copy: %v\n%s", err, out)
	}
	validRaw, err := os.ReadFile(seedPath)
	if err != nil || len(validRaw) == 0 {
		t.Fatalf("read seed genesis copy: %v", err)
	}

	filteredEnv := func(extra ...string) []string {
		var out []string
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "AII_GENESIS_CACHE=") && !strings.HasPrefix(kv, "XDG_CACHE_HOME=") {
				out = append(out, kv)
			}
		}
		return append(out, extra...)
	}

	t.Run("foreign_owner_shared_cache_refused", func(t *testing.T) {
		xdg := filepath.Join(t.TempDir(), "xdg")
		aiiDir := filepath.Join(xdg, "aii-os")
		if err := os.MkdirAll(aiiDir, 0o700); err != nil {
			t.Fatal(err)
		}
		foreignFile := filepath.Join(aiiDir, "genesis-live-v1.json")
		if err := os.WriteFile(foreignFile, validRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		fiveMinAgo := time.Now().Add(-5 * time.Minute)
		if err := os.Chtimes(foreignFile, fiveMinAgo, fiveMinAgo); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(foreignFile, 65534, 65534); err != nil {
			t.Fatal(err)
		}

		stagePath := filepath.Join(t.TempDir(), "stage", "genesis-live-v1.json")
		cmd := exec.Command("unshare", "--net", "/bin/sh", "-c",
			`ip link set lo up && exec "$1" run ./test/genesiscache -out "$2"`,
			"sh", goBin, stagePath,
		)
		cmd.Dir = repo
		cmd.Env = filteredEnv("XDG_CACHE_HOME=" + xdg)
		out, runErr := cmd.CombinedOutput()
		if _, statErr := os.Stat(stagePath); statErr == nil {
			t.Fatalf("genesiscache copied a file owned by another account (uid 65534) to %s (err=%v):\n%s", stagePath, runErr, out)
		}
		if runErr == nil {
			t.Fatalf("genesiscache succeeded offline using a foreign-owned shared cache:\n%s", out)
		}
	})

	t.Run("exact_4MiB_shared_cache_accepted_and_oversized_refused", func(t *testing.T) {
		const limit = 4 << 20
		if len(validRaw) >= limit {
			t.Fatalf("seed genesis copy (%d bytes) already reaches %d-byte limit", len(validRaw), limit)
		}
		exactLimit := make([]byte, 0, limit+1)
		exactLimit = append(exactLimit, validRaw...)
		exactLimit = append(exactLimit, bytes.Repeat([]byte(" "), limit-len(validRaw))...)

		// Counterpart at exact 4 MiB limit: valid genesis JSON padded with trailing
		// whitespace must succeed offline with zero network fetches.
		xdgOK := filepath.Join(t.TempDir(), "xdg-exact")
		aiiOK := filepath.Join(xdgOK, "aii-os")
		if err := os.MkdirAll(aiiOK, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(aiiOK, "genesis-live-v1.json"), exactLimit, 0o600); err != nil {
			t.Fatal(err)
		}
		stageOK := filepath.Join(t.TempDir(), "stage-exact", "genesis-live-v1.json")
		cmdOK := exec.Command("unshare", "--net", "/bin/sh", "-c",
			`ip link set lo up && exec "$1" run ./test/genesiscache -out "$2"`,
			"sh", goBin, stageOK,
		)
		cmdOK.Dir = repo
		cmdOK.Env = filteredEnv("XDG_CACHE_HOME=" + xdgOK)
		if out, err := cmdOK.CombinedOutput(); err != nil {
			t.Fatalf("genesiscache rejected valid %d-byte shared cache at exact 4 MiB limit: %v\n%s", len(exactLimit), err, out)
		}
		if st, err := os.Stat(stageOK); err != nil || st.Size() != limit {
			t.Fatalf("staged 4 MiB copy stat mismatch: err=%v st=%v", err, st)
		}

		// One additional whitespace byte (4 MiB + 1): identical valid genesis JSON
		// must now be refused solely by the bounded reader / size check.
		oversized := append(exactLimit, ' ')
		xdgBig := filepath.Join(t.TempDir(), "xdg-big")
		aiiBig := filepath.Join(xdgBig, "aii-os")
		if err := os.MkdirAll(aiiBig, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(aiiBig, "genesis-live-v1.json"), oversized, 0o600); err != nil {
			t.Fatal(err)
		}
		stageBig := filepath.Join(t.TempDir(), "stage-big", "genesis-live-v1.json")
		cmdBig := exec.Command("unshare", "--net", "/bin/sh", "-c",
			`ip link set lo up && exec "$1" run ./test/genesiscache -out "$2"`,
			"sh", goBin, stageBig,
		)
		cmdBig.Dir = repo
		cmdBig.Env = filteredEnv("XDG_CACHE_HOME=" + xdgBig)
		out, runErr := cmdBig.CombinedOutput()
		if _, statErr := os.Stat(stageBig); statErr == nil {
			t.Fatalf("genesiscache copied an oversized (%d bytes) shared cache to %s (err=%v):\n%s", len(oversized), stageBig, runErr, out)
		}
		if runErr == nil {
			t.Fatalf("genesiscache succeeded offline with an oversized (%d bytes) shared cache:\n%s", len(oversized), out)
		}
	})

	t.Run("outage_fallback_preserves_24h_ceiling_at_shard_entry", func(t *testing.T) {
		script, err := filepath.Abs("browsernetns.sh")
		if err != nil {
			t.Fatal(err)
		}

		// Shared copy originally 23h50m old.
		xdgNear := filepath.Join(t.TempDir(), "xdg-23h50m")
		aiiNear := filepath.Join(xdgNear, "aii-os")
		if err := os.MkdirAll(aiiNear, 0o700); err != nil {
			t.Fatal(err)
		}
		sharedNear := filepath.Join(aiiNear, "genesis-live-v1.json")
		if err := os.WriteFile(sharedNear, validRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		nearCeiling := time.Now().Add(-(23*time.Hour + 50*time.Minute))
		if err := os.Chtimes(sharedNear, nearCeiling, nearCeiling); err != nil {
			t.Fatal(err)
		}

		stageNear := filepath.Join(t.TempDir(), "stage-near", "genesis-live-v1.json")
		warmNear := exec.Command("unshare", "--net", "/bin/sh", "-c",
			`ip link set lo up && exec "$1" run ./test/genesiscache -out "$2"`,
			"sh", goBin, stageNear,
		)
		warmNear.Dir = repo
		warmNear.Env = filteredEnv("XDG_CACHE_HOME=" + xdgNear)
		if out, err := warmNear.CombinedOutput(); err != nil {
			t.Fatalf("outage fallback rejected 23h50m shared copy: %v\n%s", err, out)
		}

		// Immediate shard entry (original age 23h50m <= 24h) must succeed.
		enterNow := exec.Command("sh", script, goBin, "run", "./test/genesiscache", "-verify-offline")
		enterNow.Dir = repo
		enterNow.Env = filteredEnv("AII_GENESIS_CACHE=" + stageNear)
		if out, err := enterNow.CombinedOutput(); err != nil {
			t.Fatalf("immediate shard entry rejected 23h50m outage-fallback copy: %v\n%s", err, out)
		}

		// Advance 20m across the 24h boundary (original age 24h10m > 24h):
		// both browsernetns.sh and genesiscache -verify-offline must refuse.
		stNear, err := os.Stat(stageNear)
		if err != nil {
			t.Fatal(err)
		}
		twentyMinLater := stNear.ModTime().Add(-20 * time.Minute)
		if err := os.Chtimes(stageNear, twentyMinLater, twentyMinLater); err != nil {
			t.Fatal(err)
		}

		enterLate := exec.Command("sh", script, "true")
		enterLate.Dir = repo
		enterLate.Env = filteredEnv("AII_GENESIS_CACHE=" + stageNear)
		if out, err := enterLate.CombinedOutput(); err == nil || !strings.Contains(string(out), "cold, missing, or expired genesis copy at "+stageNear) {
			t.Fatalf("browsernetns.sh admitted a 24h10m-old outage-fallback copy 20m after warm: err=%v\n%s", err, out)
		}

		verifyLate := exec.Command(goBin, "run", "./test/genesiscache", "-verify-offline")
		verifyLate.Dir = repo
		verifyLate.Env = filteredEnv("AII_BROWSER_NETNS_ACTIVE=1", "AII_GENESIS_CACHE="+stageNear)
		if out, err := verifyLate.CombinedOutput(); err == nil {
			t.Fatalf("genesiscache -verify-offline admitted a 24h10m-old outage-fallback copy 20m after warm:\n%s", out)
		}

		// Contrast: a 2h-old shared copy (or fresh live write) retains the full 45m
		// shard window and still passes 20m after warm (original age 2h20m <= 24h).
		xdgTwoHour := filepath.Join(t.TempDir(), "xdg-2h")
		aiiTwoHour := filepath.Join(xdgTwoHour, "aii-os")
		if err := os.MkdirAll(aiiTwoHour, 0o700); err != nil {
			t.Fatal(err)
		}
		sharedTwoHour := filepath.Join(aiiTwoHour, "genesis-live-v1.json")
		if err := os.WriteFile(sharedTwoHour, validRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		twoHoursAgo := time.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(sharedTwoHour, twoHoursAgo, twoHoursAgo); err != nil {
			t.Fatal(err)
		}
		stageTwoHour := filepath.Join(t.TempDir(), "stage-2h", "genesis-live-v1.json")
		warmTwoHour := exec.Command("unshare", "--net", "/bin/sh", "-c",
			`ip link set lo up && exec "$1" run ./test/genesiscache -out "$2"`,
			"sh", goBin, stageTwoHour,
		)
		warmTwoHour.Dir = repo
		warmTwoHour.Env = filteredEnv("XDG_CACHE_HOME=" + xdgTwoHour)
		if out, err := warmTwoHour.CombinedOutput(); err != nil {
			t.Fatalf("outage fallback rejected 2h shared copy: %v\n%s", err, out)
		}
		stTwoHour, err := os.Stat(stageTwoHour)
		if err != nil {
			t.Fatal(err)
		}
		twentyMinAfterTwoHour := stTwoHour.ModTime().Add(-20 * time.Minute)
		if err := os.Chtimes(stageTwoHour, twentyMinAfterTwoHour, twentyMinAfterTwoHour); err != nil {
			t.Fatal(err)
		}
		enterTwoHour := exec.Command("sh", script, goBin, "run", "./test/genesiscache", "-verify-offline")
		enterTwoHour.Dir = repo
		enterTwoHour.Env = filteredEnv("AII_GENESIS_CACHE=" + stageTwoHour)
		if out, err := enterTwoHour.CombinedOutput(); err != nil {
			t.Fatalf("2h outage-fallback copy failed shard entry 20m after warm (real age 2h20m <= 24h): %v\n%s", err, out)
		}
	})
}

func TestBrowserNetnsRefusesColdOrExpiredGenesisCopyAndIsolatesNetwork(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("browsernetns.sh wraps Linux network namespaces")
	}
	script, err := filepath.Abs("browsernetns.sh")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("unset_cache_refused", func(t *testing.T) {
		cmd := exec.Command("sh", script, "true")
		env := os.Environ()
		filtered := env[:0:0]
		for _, kv := range env {
			if !strings.HasPrefix(kv, "AII_GENESIS_CACHE=") {
				filtered = append(filtered, kv)
			}
		}
		cmd.Env = filtered
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "browsernetns: cold, missing, or expired genesis copy at <unset>; warm it in the host namespace before entering") {
			t.Fatalf("unset cache did not fail with named cold-copy message: err=%v\n%s", err, out)
		}
	})

	t.Run("missing_cache_refused", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.json")
		cmd := exec.Command("sh", script, "true")
		cmd.Env = append(os.Environ(), "AII_GENESIS_CACHE="+missing)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "browsernetns: cold, missing, or expired genesis copy at "+missing) {
			t.Fatalf("missing cache did not fail with named cold-copy message: err=%v\n%s", err, out)
		}
	})

	t.Run("symlink_cache_refused", func(t *testing.T) {
		dir := t.TempDir()
		realFile := filepath.Join(dir, "real.json")
		if err := os.WriteFile(realFile, []byte(`{"ok":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		linkFile := filepath.Join(dir, "link.json")
		if err := os.Symlink(realFile, linkFile); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", script, "true")
		cmd.Env = append(os.Environ(), "AII_GENESIS_CACHE="+linkFile)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "browsernetns: cold, missing, or expired genesis copy at "+linkFile) {
			t.Fatalf("symlink cache did not fail with named cold-copy message: err=%v\n%s", err, out)
		}
	})

	t.Run("expired_cache_refused", func(t *testing.T) {
		expired := filepath.Join(t.TempDir(), "expired.json")
		if err := os.WriteFile(expired, []byte(`{"ok":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-50 * time.Minute)
		if err := os.Chtimes(expired, old, old); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", script, "true")
		cmd.Env = append(os.Environ(), "AII_GENESIS_CACHE="+expired)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "browsernetns: cold, missing, or expired genesis copy at "+expired) {
			t.Fatalf("expired cache did not fail with named cold-copy message: err=%v\n%s", err, out)
		}
	})

	t.Run("default_route_query_failures_refused_in_both_branches", func(t *testing.T) {
		if exec.Command("unshare", "--net", "true").Run() != nil &&
			exec.Command("unshare", "--user", "--map-root-user", "--net", "true").Run() != nil {
			t.Skip("kernel restricts unshare --net for this unprivileged user")
		}
		realIP, err := exec.LookPath("ip")
		if err != nil {
			t.Skip("no ip tool")
		}
		realUnshare, err := exec.LookPath("unshare")
		if err != nil {
			t.Skip("no unshare tool")
		}

		for _, tc := range []struct {
			name        string
			failArgs    string
			forceUserNS bool
		}{
			{name: "ipv4_direct_branch", failArgs: "route show default", forceUserNS: false},
			{name: "ipv6_direct_branch", failArgs: "-6 route show default", forceUserNS: false},
			{name: "ipv4_userns_branch", failArgs: "route show default", forceUserNS: true},
			{name: "ipv6_userns_branch", failArgs: "-6 route show default", forceUserNS: true},
			{name: "ice4_route_direct_branch", failArgs: "route add 8.8.8.8/32 dev dummy0 scope link src 198.18.0.1", forceUserNS: false},
			{name: "ice6_route_direct_branch", failArgs: "-6 route add 2001:4860:4860::8888/128 dev dummy0 src fd00:a110::1", forceUserNS: false},
			{name: "ice4_route_userns_branch", failArgs: "route add 8.8.8.8/32 dev dummy0 scope link src 198.18.0.1", forceUserNS: true},
			{name: "ice6_route_userns_branch", failArgs: "-6 route add 2001:4860:4860::8888/128 dev dummy0 src fd00:a110::1", forceUserNS: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if tc.forceUserNS && exec.Command("unshare", "--user", "--map-root-user", "--net", "true").Run() != nil {
					t.Skip("unshare --user --map-root-user --net unavailable")
				}
				binDir := t.TempDir()
				ipWrap := filepath.Join(binDir, "ip")
				ipScript := "#!/bin/sh\nif [ \"$*\" = \"" + tc.failArgs + "\" ]; then\n  echo 'simulated ip default-route query error' >&2\n  exit 2\nfi\nexec '" + realIP + "' \"$@\"\n"
				if err := os.WriteFile(ipWrap, []byte(ipScript), 0o755); err != nil {
					t.Fatal(err)
				}
				if tc.forceUserNS {
					unshareWrap := filepath.Join(binDir, "unshare")
					unshareScript := "#!/bin/sh\ncase \" $* \" in\n  *' --user '*) exec '" + realUnshare + "' \"$@\" ;;\n  *) exit 1 ;;\nesac\n"
					if err := os.WriteFile(unshareWrap, []byte(unshareScript), 0o755); err != nil {
						t.Fatal(err)
					}
				}

				cacheFile := filepath.Join(t.TempDir(), "genesis-live-v1.json")
				if err := os.WriteFile(cacheFile, []byte(`{"ok":true}`), 0o600); err != nil {
					t.Fatal(err)
				}
				marker := filepath.Join(t.TempDir(), "shard-started")
				cmd := exec.Command("sh", script, "sh", "-c", ": > '"+marker+"'")
				var env []string
				for _, kv := range os.Environ() {
					if !strings.HasPrefix(kv, "PATH=") && !strings.HasPrefix(kv, "AII_GENESIS_CACHE=") {
						env = append(env, kv)
					}
				}
				env = append(env,
					"PATH="+binDir+":"+os.Getenv("PATH"),
					"AII_GENESIS_CACHE="+cacheFile,
				)
				cmd.Env = env
				out, runErr := cmd.CombinedOutput()
				if _, statErr := os.Stat(marker); statErr == nil {
					t.Fatalf("%s treated failed '%s' query (empty stdout, exit 2) as empty table and started shard:\n%s", tc.name, tc.failArgs, out)
				}
				if runErr == nil {
					t.Fatalf("%s exited 0 despite failed '%s' query:\n%s", tc.name, tc.failArgs, out)
				}
			})
		}
	})

	t.Run("isolated_namespace_topology", func(t *testing.T) {
		if exec.Command("unshare", "--net", "true").Run() != nil &&
			exec.Command("unshare", "--user", "--map-root-user", "--net", "true").Run() != nil {
			t.Skip("kernel restricts unshare --net for this unprivileged user")
		}
		outerNS, err := os.Readlink("/proc/self/ns/net")
		if err != nil {
			t.Fatal(err)
		}
		outerPIDNS, err := os.Readlink("/proc/self/ns/pid")
		if err != nil {
			t.Fatal(err)
		}
		cacheFile := filepath.Join(t.TempDir(), "genesis-live-v1.json")
		if err := os.WriteFile(cacheFile, []byte(`{"ok":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		probe := `
			set -e
			echo "INNER_NETNS=$(readlink /proc/self/ns/net)"
			echo "INNER_PIDNS=$(readlink /proc/self/ns/pid)"
			echo "ACTIVE=${AII_BROWSER_NETNS_ACTIVE:-}"
			ip -4 -o addr show dev lo
			ip -4 -o addr show dev dummy0
			ip -6 -o addr show dev dummy0
			r4=$(ip -4 -o route get 8.8.8.8) || exit 1
			r6=$(ip -6 -o route get 2001:4860:4860::8888) || exit 1
			printf 'ICE_ROUTE4=%s\nICE_ROUTE6=%s\n' "$r4" "$r6"
			unroutable=0
			for dst4 in 1.1.1.1 9.9.9.9 203.0.113.7; do
				if ip -4 route get "$dst4" >/dev/null 2>&1; then
					echo "UNEXPECTED_ROUTE4=$dst4"
					exit 1
				fi
				unroutable=$((unroutable + 1))
			done
			for dst6 in 2606:4700:4700::1111 2620:fe::fe 2001:db8::7; do
				if ip -6 route get "$dst6" >/dev/null 2>&1; then
					echo "UNEXPECTED_ROUTE6=$dst6"
					exit 1
				fi
				unroutable=$((unroutable + 1))
			done
			echo "UNROUTABLE_OUTSIDE=$unroutable"
			def4=$(ip route show default) || exit 1
			def6=$(ip -6 route show default) || exit 1
			printf 'DEFAULT4=%s\nDEFAULT6=%s\n' "$def4" "$def6"
		`
		cmd := exec.Command("sh", script, "sh", "-c", probe)
		cmd.Env = append(os.Environ(), "AII_GENESIS_CACHE="+cacheFile)
		outBytes, err := cmd.CombinedOutput()
		out := string(outBytes)
		if err != nil {
			t.Fatalf("browsernetns.sh failed: %v\n%s", err, out)
		}
		if strings.Contains(out, "INNER_NETNS="+outerNS) {
			t.Fatalf("network namespace did not change from %s:\n%s", outerNS, out)
		}
		if !strings.Contains(out, "INNER_PIDNS="+outerPIDNS) {
			t.Fatalf("PID namespace unexpectedly changed from %s (reaper visibility broken):\n%s", outerPIDNS, out)
		}
		for _, want := range []string{
			"ACTIVE=1",
			"127.0.0.1/8",
			"198.18.0.1/24",
			"fd00:a110::1/64",
			"ICE_ROUTE4=8.8.8.8 dev dummy0 src 198.18.0.1",
			"ICE_ROUTE6=2001:4860:4860::8888",
			"dev dummy0",
			"src fd00:a110::1",
			"UNROUTABLE_OUTSIDE=6",
			"DEFAULT4=\n",
			"DEFAULT6=\n",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing expected isolated topology marker %q in:\n%s", want, out)
			}
		}
	})
}
