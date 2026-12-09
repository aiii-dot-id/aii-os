//go:build unix

package main

import (
	"errors"
	"fmt"
	"strings"
)

func readLogs(ref, run string) ([]string, error) {
	path, sum, err := splitRef(ref)
	if err != nil {
		return nil, err
	}
	f, err := Read(path, Digest(sum))
	if err != nil {
		return nil, err
	}
	names, err := parseLogs(f.Bytes(), run)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return names, nil
}

func readLogEntry(name string) ([]byte, string, error) {
	sum, path, err := entry(name)
	if err != nil {
		return nil, name, err
	}
	f, err := Read(path, Digest(sum))
	if err != nil {
		return nil, path, fmt.Errorf("the log is not what its job left: %v", err)
	}
	return f.Bytes(), path, nil
}

func readLogRef(ref string) ([]byte, string, error) {
	path, sum, err := splitRef(ref)
	if err != nil {
		return nil, ref, err
	}
	f, err := Read(path, Digest(sum))
	if err != nil {
		return nil, path, fmt.Errorf("the log is not the one its ref names: %v", err)
	}
	return f.Bytes(), path, nil
}

func readCritical(path string) ([]critical, error) {
	f, err := Read(path, Tree())
	if err != nil {
		return nil, err
	}
	return parseCritical(f.Bytes(), path)
}

func readElsewhere(ref, run string) (map[test]bool, error) {
	path, sum, err := splitRef(ref)
	if err != nil {
		return nil, err
	}
	m, err := Read(path, Digest(sum))
	if err != nil {
		return nil, err
	}
	lists, err := parseManifest(m.Bytes(), run)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	given := map[test]bool{}
	for _, l := range lists {
		f, err := Read(l[1], Digest(l[0]))
		if err != nil {
			return nil, err
		}
		if err := addElsewhere(given, f.Bytes(), run); err != nil {
			return nil, fmt.Errorf("%s: %v", l[1], err)
		}
	}
	return given, nil
}

func readAnswered(ref string, source *string) (map[test]bool, error) {
	path, sum, err := splitRef(ref)
	if err != nil {
		return nil, err
	}
	f, err := Read(path, Digest(sum))
	if err != nil {
		return nil, err
	}
	if source != nil {
		if err := boundTo(f.Bytes(), *source); err != nil {
			return nil, fmt.Errorf("%s: %v", path, err)
		}
	}
	passed, err := parseAnswered(f.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return passed, nil
}

func parseManifest(raw []byte, run string) ([][2]string, error) {
	pkg, names, err := parseSealed(raw, run, "elsewhere")
	if err != nil {
		return nil, err
	}
	if pkg != "-" {
		return nil, fmt.Errorf("the manifest's closing line names package %s, not -", pkg)
	}
	lists := make([][2]string, len(names))
	for i, n := range names {
		sum, path, err := entry(n)
		if err != nil {
			return nil, err
		}
		lists[i] = [2]string{sum, path}
	}
	return lists, nil
}

const sourcePrefix = "native unprivileged "

func boundTo(raw []byte, source string) error {
	var got []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, sourcePrefix) {
			got = append(got, strings.TrimPrefix(line, sourcePrefix))
		}
	}
	switch {
	case len(got) == 0:
		return errors.New("the unprivileged record names no run: it is not bound to this run")
	case len(got) > 1:
		return fmt.Errorf("the unprivileged record names %d runs: it is not bound to this run", len(got))
	case got[0] != source:
		return fmt.Errorf("the unprivileged record names %q, not %q: it is not bound to this run", got[0], source)
	}
	return nil
}
