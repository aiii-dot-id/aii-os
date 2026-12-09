package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

func splitRef(ref string) (string, string, error) {
	if ref == "" {
		return "", "", errors.New("the ref is empty: a file is named by PATH@SHA256")
	}
	at := strings.LastIndexByte(ref, '@')
	if at < 0 {
		return "", "", fmt.Errorf("%q is not a ref: it has no @ between a path and a digest", ref)
	}
	path, sum := ref[:at], ref[at+1:]
	switch {
	case path == "":
		return "", "", fmt.Errorf("the ref %q names no path", ref)
	case strings.ContainsAny(path, "\r\n"):
		return "", "", fmt.Errorf("the ref %q holds a line break", ref)
	case !isSHA256Hex(sum):
		return "", "", fmt.Errorf("the ref %q does not end with 64 lowercase hex characters", ref)
	}
	return path, sum, nil
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func digestOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func parseLogs(raw []byte, run string) ([]string, error) {
	pkg, names, err := parseSealed(raw, run, "logs")
	if err != nil {
		return nil, err
	}
	if pkg != "-" {
		return nil, fmt.Errorf("the list's closing line names package %s, not -", pkg)
	}
	if len(names) == 0 {
		return nil, errors.New("the list names no log")
	}
	return names, nil
}

func parseSealed(raw []byte, run, role string) (string, []string, error) {
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return "", nil, errors.New("the list is empty or cut short: it does not end with its closing line")
	}
	at := bytes.LastIndexByte(raw[:len(raw)-1], '\n') + 1
	body, last := raw[:at], string(raw[at:len(raw)-1])
	f := strings.Fields(last)
	if !strings.HasPrefix(last, "# end ") || len(f) != 7 || last != strings.Join(f, " ") {
		return "", nil, fmt.Errorf("the list's last line %q is not its closing line", last)
	}
	if f[2] != run || f[4] != role {
		return "", nil, fmt.Errorf("the list's closing line names run %s and role %s, not run %s and role %s", f[2], f[4], run, role)
	}
	n, err := strconv.Atoi(f[5])
	if err != nil || n < 0 || strconv.Itoa(n) != f[5] {
		return "", nil, fmt.Errorf("the list's closing line count %q is not a number", f[5])
	}
	if f[6] != digestOf(body) {
		return "", nil, errors.New("the list's names do not match the digest of its closing line")
	}
	var names []string
	if len(body) > 0 {
		names = strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	}
	for _, name := range names {
		if name == "" || strings.ContainsAny(name, "\r") || strings.HasPrefix(name, "#") {
			return "", nil, fmt.Errorf("%q is not a name a list can hold", name)
		}
	}
	if len(names) != n {
		return "", nil, fmt.Errorf("the list holds %d names, and its closing line says %d", len(names), n)
	}
	return f[3], names, nil
}

func entry(name string) (string, string, error) {
	sum, path, ok := strings.Cut(name, " ")
	if !ok || !isSHA256Hex(sum) || path == "" {
		return "", "", fmt.Errorf("the list entry %q is not a file's digest and its path", name)
	}
	return sum, path, nil
}

func addElsewhere(given map[test]bool, raw []byte, run string) error {
	pkg, names, err := parseSealed(raw, run, "elsewhere")
	if err != nil {
		return err
	}
	short, ok := strings.CutPrefix(pkg, "./")
	if !ok || short == "" {
		return fmt.Errorf("the list's closing line names package %s, not a package of the tree", pkg)
	}
	for _, n := range names {
		if strings.ContainsAny(n, "/ \t") {
			return fmt.Errorf("%q is not a top-level test", n)
		}
		given[test{short, n}] = true
	}
	return nil
}

func parseAnswered(raw []byte) (map[test]bool, error) {
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("the unprivileged record is empty or cut short: it does not end with its stage's closing line")
	}
	lines := strings.Split(string(raw[:len(raw)-1]), "\n")
	if !unprivilegedClose.MatchString(lines[len(lines)-1]) {
		return nil, errors.New("the unprivileged record's last line is not its stage's closing line")
	}
	passed := map[test]bool{}
	for _, line := range lines[:len(lines)-1] {
		if m := unprivilegedPass.FindStringSubmatch(line); m != nil {
			passed[test{m[1], m[2]}] = true
		}
	}
	return passed, nil
}
