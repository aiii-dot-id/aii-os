//go:build (darwin && !ios) || (linux && !android)

package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func resolveCredentialTarget(store string) (string, error) {
	cur := filepath.Clean(store)
	for depth := 0; depth < 40; depth++ {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return resolved, nil
		} else if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return "", fmt.Errorf("cannot identify the operator credential location %q: %w", store, err)
		}
		dir, rest := cur, ""
		for {
			info, err := os.Lstat(dir)
			if err == nil && info.Mode()&os.ModeSymlink != 0 {
				target, rerr := os.Readlink(dir)
				if rerr != nil {
					return "", fmt.Errorf("cannot identify the operator credential location %q: %w", store, rerr)
				}
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(dir), target)
				}
				cur = filepath.Clean(filepath.Join(target, rest))
				break
			}
			if err == nil {
				if rest != "" && !info.IsDir() {
					return "", fmt.Errorf("cannot identify the operator credential location %q: %w", store, syscall.ENOTDIR)
				}
				resolvedDir, eerr := filepath.EvalSymlinks(dir)
				if eerr != nil {
					return "", fmt.Errorf("cannot identify the operator credential location %q: %w", store, eerr)
				}
				return filepath.Join(resolvedDir, rest), nil
			}
			if !os.IsNotExist(err) {
				return "", fmt.Errorf("cannot identify the operator credential location %q: %w", store, err)
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return filepath.Join(dir, rest), nil
			}
			rest = filepath.Join(filepath.Base(dir), rest)
			dir = parent
		}
	}
	return "", fmt.Errorf("cannot identify the operator credential location %q: too many links", store)
}

func withSeatbeltCredentialStores(profile string, stores []string) (string, error) {
	var names, parents []string
	for _, store := range stores {
		if !filepath.IsAbs(store) || filepath.Clean(store) == "/" {
			return "", &storeRefusal{cause: storeNotAbsolute, data: store}
		}
		resolvedTarget, err := resolveCredentialTarget(store)
		if err != nil {
			return "", &storeRefusal{cause: storeNotIdentified, data: store, err: err}
		}
		for _, name := range []string{firewall.ResolveSlot(store), firewall.ResolvePath(store), resolvedTarget} {
			if name == "/" || !filepath.IsAbs(name) {
				return "", &storeRefusal{cause: storeNotIdentified, data: store}
			}
			names = append(names, name)
			for p := name; p != "/"; p = filepath.Dir(p) {
				parents = append(parents, p)
			}
		}
	}
	var out strings.Builder
	out.WriteString(profile)
	for _, group := range []struct {
		paths      []string
		ops, match string
	}{
		{names, "file-read* file-write* file-read-metadata", "subpath"},
		{parents, "file-write-unlink", "literal"},
	} {
		slices.Sort(group.paths)
		for _, p := range slices.Compact(group.paths) {
			q, err := firewall.SBPLString(p)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&out, "(deny %s (%s %s))\n", group.ops, group.match, q)
		}
	}
	return out.String(), nil
}
