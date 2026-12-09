// genesiscache warms and verifies a run-private copy of the live genesis
// artifacts before the browser scope enters its isolated network namespaces,
// and verifies in a separate child process inside the offline namespace that
// the copy reads and verifies without network access.
//
//	go run ./test/genesiscache -out FILE
//	    In the host network namespace: writes a fresh (<= 15m old, >= 45m TTL
//	    remaining), account-owned 0600 copy at FILE under a 0700 parent
//	    directory, reusing the account's shared cache when it has >= 45m of its
//	    1-hour TTL remaining or fetching live otherwise, and verifies Ring 0,
//	    bootstrap and Ring 5 against the shipped pinned root.
//
//	go run ./test/genesiscache -verify-offline
//	    Inside test/browsernetns.sh (AII_BROWSER_NETNS_ACTIVE=1): verifies in a
//	    fresh process with no default route that AII_GENESIS_CACHE is a valid
//	    0600 regular file with >= 15m TTL remaining and passes LiveRing5
//	    verification without network fetches.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
)

const (
	// Stage preflight requires at least 45m of the 1h cacheTTL remaining (age <= 15m).
	maxWarmAge = 15 * time.Minute
	// Offline shard entry requires age <= 45m (>= 15m remaining).
	maxOfflineAge = 45 * time.Minute
	// A fresh live fetch must write a file no older than 5m on disk.
	maxFreshWriteAge = 5 * time.Minute
	// Stale outage-fallback floor: when the live service rate-limits or refuses (429/402),
	// a verified account-owned shared copy within 24h remains usable after one
	// live refresh attempt.
	maxStaleFallbackAge = 24 * time.Hour
	staleSeedOffset     = 61 * time.Minute
	// Upper bound on a genesis cache JSON payload read from disk.
	maxGenesisCacheBytes = 4 << 20
)

func main() {
	out := flag.String("out", "", "run-private genesis cache file path to warm in the host namespace")
	verifyOffline := flag.Bool("verify-offline", false, "verify AII_GENESIS_CACHE offline inside browsernetns")
	flag.Parse()

	var err error
	switch {
	case *verifyOffline && *out == "" && flag.NArg() == 0:
		err = runVerifyOffline()
	case !*verifyOffline && *out != "" && flag.NArg() == 0:
		err = runWarm(*out)
	default:
		err = errors.New("usage: genesiscache (-out FILE | -verify-offline)")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "genesiscache:", err)
		os.Exit(1)
	}
}

func runWarm(stagePath string) error {
	stagePath, err := filepath.Abs(stagePath)
	if err != nil {
		return err
	}
	parent := filepath.Dir(stagePath)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("create stage genesis directory %s: %w", parent, err)
	}
	if err := os.Chmod(parent, 0o700); err != nil {
		return fmt.Errorf("chmod 0700 %s: %w", parent, err)
	}

	// Inspect the account's shared cache before overriding AII_GENESIS_CACHE,
	// without moving or deleting the shared copy.
	if err := os.Unsetenv("AII_GENESIS_CACHE"); err != nil {
		return err
	}
	shared := genesislive.CachePath()
	copiedFresh := false
	seededStale := false
	var sharedModTime time.Time
	if shared != "" && shared != stagePath {
		if raw, modTime, ok := readFreshPrivateFile(shared, maxWarmAge); ok {
			if err := writePrivateFile(stagePath, raw, modTime); err == nil {
				copiedFresh = true
			}
		} else if raw, modTime, ok := readFreshPrivateFile(shared, maxStaleFallbackAge); ok {
			sharedModTime = modTime
			if err := writePrivateFile(stagePath, raw, time.Now().Add(-staleSeedOffset)); err == nil {
				seededStale = true
			}
		}
	}

	if !copiedFresh && !seededStale {
		_ = os.Remove(stagePath)
		_ = os.Remove(stagePath + ".lock")
	}
	if err := os.Setenv("AII_GENESIS_CACHE", stagePath); err != nil {
		return err
	}
	ring5, err := genesistest.LiveRing5()
	if err != nil {
		_ = os.Remove(stagePath)
		return fmt.Errorf("warm and verify live genesis artifacts: %w", err)
	}
	if ring5 == "" {
		_ = os.Remove(stagePath)
		return errors.New("verified Ring 5 posture is empty")
	}

	outageFallback := false
	if seededStale {
		if raw, _, ok := readFreshPrivateFile(stagePath, maxStaleFallbackAge); ok {
			if _, _, fresh := readFreshPrivateFile(stagePath, maxFreshWriteAge); !fresh {
				outageFallback = true
				now := time.Now()
				// Preserve the 24h outage-fallback ceiling across offline shard entry:
				// t_shard - fallbackModTime <= 45m implies t_shard - sharedModTime <= 24h.
				fallbackModTime := sharedModTime.Add(maxStaleFallbackAge - maxOfflineAge)
				if fallbackModTime.After(now) {
					fallbackModTime = now
				}
				if now.Sub(fallbackModTime) > maxOfflineAge {
					_ = os.Remove(stagePath)
					return fmt.Errorf("shared genesis fallback copy at %s expired (>= %s old)", shared, maxStaleFallbackAge)
				}
				if err := writePrivateFile(stagePath, raw, fallbackModTime); err != nil {
					_ = os.Remove(stagePath)
					return fmt.Errorf("refresh fallback stage copy %s: %w", stagePath, err)
				}
			}
		}
	}

	maxAge := maxFreshWriteAge
	if outageFallback {
		maxAge = maxOfflineAge
	} else if copiedFresh {
		maxAge = maxWarmAge
	}
	if _, _, ok := readFreshPrivateFile(stagePath, maxAge); !ok {
		_ = os.Remove(stagePath)
		return fmt.Errorf("stage genesis cache %s was not persisted as a fresh private regular file (<= %s old)", stagePath, maxAge)
	}
	fmt.Println(stagePath)
	return nil
}

func runVerifyOffline() error {
	if os.Getenv("AII_BROWSER_NETNS_ACTIVE") != "1" {
		return errors.New("offline verification must run inside test/browsernetns.sh (AII_BROWSER_NETNS_ACTIVE=1)")
	}
	path := os.Getenv("AII_GENESIS_CACHE")
	if path == "" {
		return errors.New("AII_GENESIS_CACHE is unset inside isolated browser network namespace")
	}
	if _, _, ok := readFreshPrivateFile(path, maxOfflineAge); !ok {
		return fmt.Errorf("cold, missing, or expired genesis copy at %s inside isolated browser network namespace", path)
	}
	ring5, err := genesistest.LiveRing5()
	if err != nil {
		return fmt.Errorf("verify cached genesis artifacts offline from %s: %w", path, err)
	}
	if ring5 == "" {
		return errors.New("verified offline Ring 5 posture is empty")
	}
	return nil
}

func readFreshPrivateFile(path string, maxAge time.Duration) ([]byte, time.Time, bool) {
	f, st, ok := openOwnedPrivateFile(path)
	if !ok {
		return nil, time.Time{}, false
	}
	defer f.Close()
	if st.Size() <= 0 || st.Size() > maxGenesisCacheBytes {
		return nil, time.Time{}, false
	}
	age := time.Since(st.ModTime())
	if age < -time.Minute || age > maxAge {
		return nil, time.Time{}, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxGenesisCacheBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > maxGenesisCacheBytes {
		return nil, time.Time{}, false
	}
	return raw, st.ModTime(), true
}

func writePrivateFile(path string, raw []byte, modTime time.Time) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".stage-genesis-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o600); err != nil {
			cleanup()
			return err
		}
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(tmpName, modTime, modTime); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
