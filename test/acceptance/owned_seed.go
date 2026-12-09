//go:build acceptance

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func prepareOwnedTarget(ctx context.Context, getenv func(string) string, seedPath string, expected [sha256.Size]byte) (target, error) {
	if getenv("AII_ACCEPTANCE_DISPOSABLE") != "1" {
		return target{}, &refusal{needDisposable, "the attempt parent must be declared disposable"}
	}
	live := getenv(liveIdentitiesEnv)
	if !filepath.IsAbs(live) {
		return target{}, &refusal{needLiveNamed, "an absolute protected root is required"}
	}
	parent := getenv("AII_ROOT")
	if !filepath.IsAbs(parent) {
		return target{}, &refusal{needSlotNamed, "the owned launcher requires an absolute attempt parent"}
	}
	checkOutside, err := checkLivePaths(filepath.Clean(live))
	if err != nil {
		return target{}, err
	}
	if err := checkOutside(filepath.Clean(parent)); err != nil {
		return target{}, err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return target{}, err
	}
	if err := checkOutside(parent); err != nil {
		return target{}, err
	}
	if err := ctx.Err(); err != nil {
		return target{}, err
	}
	if !filepath.IsAbs(seedPath) {
		return target{}, fmt.Errorf("seed archive requires an absolute file path")
	}
	if err := checkOutside(seedPath); err != nil {
		return target{}, err
	}
	realDir, err := filepath.EvalSymlinks(filepath.Dir(seedPath))
	if err != nil {
		return target{}, err
	}
	if err := checkOutside(realDir); err != nil {
		return target{}, err
	}
	dir, err := os.OpenRoot(realDir)
	if err != nil {
		return target{}, err
	}
	defer dir.Close()
	name := filepath.Base(seedPath)
	prior, err := dir.Lstat(name)
	if err != nil {
		return target{}, err
	}
	if !prior.Mode().IsRegular() {
		return target{}, fmt.Errorf("seed archive must be a regular file")
	}
	seed, err := dir.OpenFile(name, os.O_RDONLY|seedReadFlags, 0)
	if err != nil {
		return target{}, err
	}
	defer seed.Close()
	if err := admitOpenedSeed(seedPath, prior, seed, checkOutside); err != nil {
		return target{}, err
	}
	slot, err := restoreOwnedSlot(ctx, parent, seed, expected)
	if err != nil {
		return target{}, err
	}
	slotEnv := func(key string) string {
		switch key {
		case "AII_ROOT":
			return parent
		case "AII_SLOT":
			return filepath.Base(slot)
		}
		return getenv(key)
	}
	t, err := resolveTarget(slotEnv, live)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return target{}, errors.Join(err, os.RemoveAll(slot))
	}
	return t, nil
}

func admitOpenedSeed(name string, prior os.FileInfo, seed *os.File, outside func(string) error) error {
	opened, err := seed.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(prior, opened) {
		return fmt.Errorf("seed archive changed before opening")
	}
	real, err := filepath.EvalSymlinks(name)
	if err != nil {
		return err
	}
	if err := outside(real); err != nil {
		return err
	}
	current, err := os.Stat(real)
	if err != nil {
		return err
	}
	if !os.SameFile(current, opened) {
		return fmt.Errorf("seed archive path no longer names the opened file")
	}
	if firewall.Names(opened, seed) != 1 {
		return fmt.Errorf("seed archive must have one filesystem name")
	}
	return nil
}

func verifySeedDigest(ctx context.Context, seed io.ReadSeeker, expected [sha256.Size]byte) error {
	if _, err := seed.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek seed before hash: %w", err)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, seedReader{ctx, seed}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !bytes.Equal(hash.Sum(nil), expected[:]) {
		return fmt.Errorf("seed SHA-256 differs from the frozen digest")
	}
	if _, err := seed.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind seed after hash: %w", err)
	}
	return nil
}

func restoreOwnedSlot(ctx context.Context, parent string, seed io.ReadSeeker, expected [sha256.Size]byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := verifySeedDigest(ctx, seed, expected); err != nil {
		return "", err
	}
	slot, err := os.MkdirTemp(parent, "slot-")
	if err != nil {
		return "", err
	}
	if err := unpackSeed(ctx, slot, seed, expected); err != nil {
		return "", errors.Join(err, os.RemoveAll(slot))
	}
	return slot, nil
}

type seedReader struct {
	ctx context.Context
	r   io.Reader
}

func (r seedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func unpackSeed(ctx context.Context, slot string, seed io.Reader, expected [sha256.Size]byte) error {
	root, err := os.OpenRoot(slot)
	if err != nil {
		return err
	}
	defer root.Close()
	hash := sha256.New()
	r := io.TeeReader(seedReader{ctx, seed}, hash)
	tr := tar.NewReader(r)
	seen := make(map[string]bool)
	files := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read seed member: %w", err)
		}
		name := path.Clean(h.Name)
		if h.Name == "" || path.IsAbs(h.Name) || strings.Contains("/"+h.Name+"/", "/../") {
			return fmt.Errorf("invalid seed member %q", h.Name)
		}
		local, err := filepath.Localize(name)
		if err != nil {
			return fmt.Errorf("invalid seed member %q: %w", h.Name, err)
		}
		if seen[name] {
			return fmt.Errorf("repeated seed member %q", h.Name)
		}
		seen[name] = true
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(local, 0700)
		case tar.TypeReg:
			if err = root.MkdirAll(filepath.Dir(local), 0700); err != nil {
				return err
			}
			f, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, seedReader{ctx, tr})
			if err := errors.Join(copyErr, f.Close()); err != nil {
				return err
			}
			files++
		default:
			return fmt.Errorf("seed member %q is neither a directory nor a regular file", h.Name)
		}
		if err != nil {
			return err
		}
	}

	var padding [32 << 10]byte
	for {
		n, err := r.Read(padding[:])
		if len(bytes.Trim(padding[:n], "\x00")) != 0 {
			return fmt.Errorf("unexpected data after seed archive")
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if files == 0 {
		return fmt.Errorf("seed contains no regular files")
	}
	if !bytes.Equal(hash.Sum(nil), expected[:]) {
		return fmt.Errorf("seed SHA-256 differs from the frozen digest")
	}
	return ctx.Err()
}
