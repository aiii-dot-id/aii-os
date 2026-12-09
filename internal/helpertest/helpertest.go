package helpertest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	EnvDir = "AII_TEST_HELPERS_DIR"

	EnvCommit = "AII_TEST_HELPERS_COMMIT"

	EnvManifestSHA256 = "AII_TEST_HELPERS_MANIFEST_SHA256"

	ManifestName = "manifest.txt"
)

var (
	buildCommit         string
	buildManifestSHA256 string
)

type Selection struct {
	Commit         string
	ManifestSHA256 string
	Paths          map[string]string
	Digests        map[string]string
}

func Resolve(names ...string) (*Selection, bool, error) {
	rawDir, set := os.LookupEnv(EnvDir)
	if !set {
		return nil, false, nil
	}
	dir := strings.TrimSpace(rawDir)
	if dir == "" {
		return nil, true, fmt.Errorf("helpertest: %s is set but empty", EnvDir)
	}
	wantCommit, wantManifestHex, err := expectedProvenance()
	if err != nil {
		return nil, true, err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, true, fmt.Errorf("helpertest: resolve %s: %w", EnvDir, err)
	}
	info, err := os.Lstat(absDir)
	if err != nil {
		return nil, true, fmt.Errorf("helpertest: stat %s: %w", absDir, err)
	}
	if !info.IsDir() {
		return nil, true, fmt.Errorf("helpertest: %s is not a real directory", absDir)
	}
	manifestPath := filepath.Join(absDir, ManifestName)
	commit, manifestHex, manifestDigests, err := loadManifest(manifestPath, wantCommit, wantManifestHex)
	if err != nil {
		return nil, true, err
	}
	sel, err := verifyHelpers(absDir, commit, manifestHex, manifestDigests, names)
	if err != nil {
		return nil, true, err
	}
	return sel, true, nil
}

func Copy(name, dir string) (string, bool, error) {
	sel, prebuilt, err := Resolve(name)
	if !prebuilt || err != nil {
		return "", prebuilt, err
	}
	dst := filepath.Join(dir, PlatformName(name))
	if err := copyFile(sel.Paths[name], dst); err != nil {
		return "", true, fmt.Errorf("helpertest: copy helper %q: %w", PlatformName(name), err)
	}
	got, err := hashFile(dst)
	if err != nil {
		return "", true, fmt.Errorf("helpertest: hash copied helper %q: %w", PlatformName(name), err)
	}
	if got != sel.Digests[name] {
		return "", true, fmt.Errorf("helpertest: copied helper %q sha256 %s, manifest has %s", PlatformName(name), got, sel.Digests[name])
	}
	return dst, true, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func FormatLog(pkg string, sel *Selection, names ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "test preparation package=%s mode=prebuilt commit=%s manifest_sha256=%s", pkg, sel.Commit, sel.ManifestSHA256)
	for _, name := range names {
		fmt.Fprintf(&b, " %s=%s", PlatformName(name), sel.Digests[name])
	}
	return b.String()
}

func WithoutEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (strings.EqualFold(k, EnvDir) || strings.EqualFold(k, EnvCommit) || strings.EqualFold(k, EnvManifestSHA256)) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func BuildStamped() bool {
	return buildCommit != "" || buildManifestSHA256 != ""
}

func StampedProvenance() (commit, manifestSHA256 string) {
	return buildCommit, buildManifestSHA256
}

func PlatformName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func expectedProvenance() (commit, manifestHex string, err error) {
	commit, err = resolveExpectation("commit", buildCommit, EnvCommit, 40)
	if err != nil {
		return "", "", err
	}
	manifestHex, err = resolveExpectation("manifest sha256", buildManifestSHA256, EnvManifestSHA256, 64)
	if err != nil {
		return "", "", err
	}
	return commit, manifestHex, nil
}

func resolveExpectation(label, buildVal, envKey string, wantLen int) (string, error) {
	envVal, envSet := os.LookupEnv(envKey)
	envVal = strings.TrimSpace(envVal)
	if buildVal != "" {
		if !isLowerHex(buildVal, wantLen) {
			return "", fmt.Errorf("helpertest: invalid build-stamped %s %q", label, buildVal)
		}
		if envSet && envVal != buildVal {
			return "", fmt.Errorf("helpertest: %s %q disagrees with build-stamped %s %q", envKey, envVal, label, buildVal)
		}
		return buildVal, nil
	}
	if !envSet || envVal == "" {
		return "", fmt.Errorf("helpertest: missing expected %s (%s unset and binary has no build stamp)", label, envKey)
	}
	if !isLowerHex(envVal, wantLen) {
		return "", fmt.Errorf("helpertest: invalid %s %q (want %d lowercase hex chars)", envKey, envVal, wantLen)
	}
	return envVal, nil
}

func loadManifest(path, wantCommit, wantManifestHex string) (string, string, map[string]string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", "", nil, fmt.Errorf("helpertest: stat %s: %w", ManifestName, err)
	}
	if !fi.Mode().IsRegular() {
		return "", "", nil, fmt.Errorf("helpertest: %s is not a regular file", ManifestName)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", nil, fmt.Errorf("helpertest: read %s: %w", ManifestName, err)
	}
	sum := sha256.Sum256(raw)
	gotManifestHex := hex.EncodeToString(sum[:])
	commit, goos, goarch, digests, err := parseManifest(raw)
	if err != nil {
		return "", "", nil, err
	}
	if commit != wantCommit {
		return "", "", nil, fmt.Errorf("helpertest: %s commit %s does not match expected commit %s", ManifestName, commit, wantCommit)
	}
	if goos != runtime.GOOS || goarch != runtime.GOARCH {
		return "", "", nil, fmt.Errorf("helpertest: %s target %s/%s does not match runtime %s/%s", ManifestName, goos, goarch, runtime.GOOS, runtime.GOARCH)
	}
	if gotManifestHex != wantManifestHex {
		return "", "", nil, fmt.Errorf("helpertest: %s manifest sha256 mismatch: got %s, expected %s", ManifestName, gotManifestHex, wantManifestHex)
	}
	return commit, gotManifestHex, digests, nil
}

func parseManifest(raw []byte) (commit, goos, goarch string, digests map[string]string, err error) {
	digests = make(map[string]string)
	seen := make(map[string]bool)
	for i, rawLine := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || k == "" || v == "" {
			return "", "", "", nil, fmt.Errorf("helpertest: %s:%d malformed entry", ManifestName, i+1)
		}
		if seen[k] {
			return "", "", "", nil, fmt.Errorf("helpertest: %s:%d duplicate key %q", ManifestName, i+1, k)
		}
		seen[k] = true
		switch k {
		case "commit":
			if !isLowerHex(v, 40) {
				return "", "", "", nil, fmt.Errorf("helpertest: %s:%d invalid commit %q", ManifestName, i+1, v)
			}
			commit = v
		case "goos":
			goos = v
		case "goarch":
			goarch = v
		default:
			if !validSingleSegment(k) {
				return "", "", "", nil, fmt.Errorf("helpertest: %s:%d invalid helper filename %q", ManifestName, i+1, k)
			}
			if !isLowerHex(v, 64) {
				return "", "", "", nil, fmt.Errorf("helpertest: %s:%d invalid sha256 for %q", ManifestName, i+1, k)
			}
			digests[k] = v
		}
	}
	if commit == "" {
		return "", "", "", nil, fmt.Errorf("helpertest: %s missing commit", ManifestName)
	}
	return commit, goos, goarch, digests, nil
}

func verifyHelpers(absDir, commit, manifestHex string, manifestDigests map[string]string, names []string) (*Selection, error) {
	sel := &Selection{
		Commit:         commit,
		ManifestSHA256: manifestHex,
		Paths:          make(map[string]string, len(names)),
		Digests:        make(map[string]string, len(names)),
	}
	for _, name := range names {
		if !validSingleSegment(name) {
			return nil, fmt.Errorf("helpertest: invalid helper name %q", name)
		}
		file := PlatformName(name)
		wantHex, ok := manifestDigests[file]
		if !ok {
			return nil, fmt.Errorf("helpertest: helper %q missing from %s", file, ManifestName)
		}
		full := filepath.Join(absDir, file)
		fi, err := os.Lstat(full)
		if err != nil {
			return nil, fmt.Errorf("helpertest: stat helper %q: %w", file, err)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("helpertest: helper %q is not a regular file", file)
		}
		gotHex, err := hashFile(full)
		if err != nil {
			return nil, fmt.Errorf("helpertest: hash helper %q: %w", file, err)
		}
		if gotHex != wantHex {
			return nil, fmt.Errorf("helpertest: helper %q sha256 mismatch: got %s, manifest has %s", file, gotHex, wantHex)
		}
		sel.Paths[name] = full
		sel.Digests[name] = gotHex
	}
	return sel, nil
}

func validSingleSegment(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00 \t\r\n") || filepath.Base(name) != name {
		return false
	}
	return true
}

func isLowerHex(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
