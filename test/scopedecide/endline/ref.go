package endline

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

func Ref(path, sum string) string { return path + "@" + sum }

func SplitRef(ref string) (string, string, error) {
	if ref == "" {
		return "", "", errors.New("the ref is empty: a list is named by PATH@SHA256")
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
	case !isHex64(sum):
		return "", "", fmt.Errorf("the ref %q does not end with 64 lowercase hex characters", ref)
	}
	return path, sum, nil
}

func OpenRef(ref string) (opener.File, error) {
	path, sum, err := SplitRef(ref)
	if err != nil {
		return opener.File{}, err
	}
	return opener.Read(path, opener.Digest(sum))
}

func ReadRef(ref, run, pkg, role string) ([]string, opener.File, error) {
	f, err := OpenRef(ref)
	if err != nil {
		return nil, opener.File{}, err
	}
	names, err := Parse(f.Bytes(), run, pkg, role)
	if err != nil {
		path, _, _ := SplitRef(ref)
		return nil, opener.File{}, fmt.Errorf("%s: %v", path, err)
	}
	return names, f, nil
}

func WriteManifest(path, run, pkg, role string, refs []string) (string, error) {
	entries := make([]string, len(refs))
	for i, r := range refs {
		p, sum, err := SplitRef(r)
		if err != nil {
			return "", err
		}
		entries[i] = sum + " " + p
	}
	sum, err := WriteFile(path, run, pkg, role, entries)
	if err != nil {
		return "", err
	}
	return Ref(path, sum), nil
}

func ReadManifest(ref, run, pkg, role string) ([]string, error) {
	entries, _, err := ReadRef(ref, run, pkg, role)
	if err != nil {
		return nil, err
	}
	refs := make([]string, len(entries))
	for i, e := range entries {
		sum, p, ok := strings.Cut(e, " ")
		if !ok || !isHex64(sum) || p == "" {
			return nil, fmt.Errorf("the manifest entry %q is not a digest and a path", e)
		}
		refs[i] = Ref(p, sum)
	}
	return refs, nil
}

func isHex64(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}
