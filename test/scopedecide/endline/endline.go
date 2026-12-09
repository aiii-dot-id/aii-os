package endline

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"
)

const prefix = "# end "

func Format(run, pkg, role string, names []string) ([]byte, error) {
	if err := checkFields(run, pkg, role); err != nil {
		return nil, err
	}
	var body bytes.Buffer
	for _, n := range names {
		if err := checkName(n); err != nil {
			return nil, err
		}
		body.WriteString(n)
		body.WriteByte('\n')
	}
	sum := sha256.Sum256(body.Bytes())
	fmt.Fprintf(&body, "%s%s %s %s %d %s\n", prefix, run, pkg, role, len(names), hex.EncodeToString(sum[:]))
	return body.Bytes(), nil
}

func Parse(raw []byte, run, pkg, role string) ([]string, error) {
	if err := checkFields(run, pkg, role); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("the list is empty: it has no closing line")
	}
	if raw[len(raw)-1] != '\n' {
		return nil, errors.New("the list does not end with a newline: it is cut short")
	}
	at := bytes.LastIndexByte(raw[:len(raw)-1], '\n') + 1
	body, last := raw[:at], string(raw[at:len(raw)-1])
	f := strings.Fields(last)
	if !strings.HasPrefix(last, prefix) || len(f) != 7 || last != strings.Join(f, " ") {
		return nil, fmt.Errorf("the list's last line %q is not its closing line", last)
	}
	if f[2] != run {
		return nil, fmt.Errorf("the list's closing line names run %s, not this run %s", f[2], run)
	}
	if f[3] != pkg {
		return nil, fmt.Errorf("the list's closing line names package %s, not %s", f[3], pkg)
	}
	if f[4] != role {
		return nil, fmt.Errorf("the list's closing line names role %s, not %s", f[4], role)
	}
	n, err := strconv.Atoi(f[5])
	if err != nil || n < 0 || strconv.Itoa(n) != f[5] {
		return nil, fmt.Errorf("the list's closing line count %q is not a number", f[5])
	}
	sum := sha256.Sum256(body)
	if f[6] != hex.EncodeToString(sum[:]) {
		return nil, errors.New("the list's names do not match the digest of its closing line")
	}
	var names []string
	if len(body) > 0 {
		names = strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	}
	for _, name := range names {
		if err := checkName(name); err != nil {
			return nil, err
		}
	}
	if len(names) != n {
		return nil, fmt.Errorf("the list holds %d names, and its closing line says %d", len(names), n)
	}
	return names, nil
}

func ReadFile(path, run, pkg, role string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	names, err := Parse(raw, run, pkg, role)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return names, nil
}

func WriteFile(path, run, pkg, role string, names []string) (string, error) {
	raw, err := Format(run, pkg, role, names)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func checkFields(run, pkg, role string) error {
	for _, f := range []struct{ what, v string }{{"run token", run}, {"package", pkg}, {"role", role}} {
		if f.v == "" || strings.IndexFunc(f.v, unicode.IsSpace) >= 0 {
			return fmt.Errorf("the %s %q is empty or holds a space", f.what, f.v)
		}
	}
	return nil
}

func checkName(name string) error {
	if name == "" || strings.ContainsAny(name, "\r\n") || strings.HasPrefix(name, "#") {
		return fmt.Errorf("%q is not a name a list can hold", name)
	}
	return nil
}
