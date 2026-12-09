package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func PluginStorageLeaf(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

func pluginStorageDir(base, id string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(base, ".by-id", PluginStorageLeaf(id))
}

func PluginStorageDir(base, id string) string {
	return pluginStorageDir(base, id)
}

func PluginSetAsideDir(base, bucketID string) string {
	if base == "" || bucketID == "" {
		return ""
	}
	return filepath.Join(base, ".setaside", PluginStorageLeaf(bucketID))
}

func PluginLegacyDir(base, id string) string {
	if base == "" || id == "" {
		return ""
	}
	return filepath.Join(base, sanitizeToken(id))
}

type LegacyDirStatus int

const (
	LegacyDirAbsent LegacyDirStatus = iota
	LegacyDirOwned
	LegacyDirAmbiguous
	LegacyDirUnowned
)

func IsDirLink(path string) (bool, error) {
	if path == "" {
		return false, nil
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	if _, err := os.Readlink(path); err == nil {
		return true, nil
	}
	return false, nil
}

func CheckContainedStorageDir(base, dir string) error {
	return CheckContainedNamespaceDir(base, ".by-id", dir)
}

func CheckManagedStorageRoot(base, namespace string) error {
	if base == "" {
		return nil
	}
	if namespace == "" || namespace == "." || namespace == ".." || strings.ContainsAny(namespace, `/\`) {
		return fmt.Errorf("invalid storage namespace %q: %w", namespace, fs.ErrInvalid)
	}
	baseInfo, err := os.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if baseInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("storage base %s is redirected: %w", base, fs.ErrPermission)
	}
	if _, rerr := os.Readlink(base); rerr == nil {
		return fmt.Errorf("storage base %s is redirected: %w", base, fs.ErrPermission)
	}
	if !baseInfo.IsDir() {
		return fmt.Errorf("storage base %s is not a directory: %w", base, fs.ErrInvalid)
	}
	baseRoot, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer baseRoot.Close()

	nsPath := filepath.Join(base, namespace)
	nsInfo, err := baseRoot.Lstat(namespace)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if isRootLink(baseRoot, namespace, nsInfo) {
		return fmt.Errorf("storage root %s links outside %s: %w", nsPath, base, fs.ErrPermission)
	}
	if !nsInfo.IsDir() {
		return fmt.Errorf("storage root %s is not a directory: %w", nsPath, fs.ErrInvalid)
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return fmt.Errorf("resolve storage base %s: %w", base, err)
	}
	realRoot, err := filepath.EvalSymlinks(nsPath)
	if err != nil {
		return fmt.Errorf("resolve storage root %s: %w", nsPath, err)
	}
	rootRel, err := filepath.Rel(realBase, realRoot)
	if err != nil || rootRel != namespace {
		return fmt.Errorf("storage root %s escapes %s: %w", nsPath, realBase, fs.ErrPermission)
	}
	return nil
}

var (
	lstatStorageDir       = os.Lstat
	lstatUnderStorageRoot = func(r *os.Root, name string) (fs.FileInfo, error) { return r.Lstat(name) }
	statUnderStorageRoot  = func(r *os.Root, name string) (fs.FileInfo, error) { return r.Stat(name) }
)

func CheckContainedNamespaceDir(base, namespace, dir string) error {
	if base == "" || dir == "" {
		return nil
	}
	if err := CheckManagedStorageRoot(base, namespace); err != nil {
		return err
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return fmt.Errorf("resolve storage base %s: %w", base, err)
	}
	absNS := filepath.Join(absBase, namespace)
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve storage directory %s: %w", dir, err)
	}
	wantRel, err := filepath.Rel(absNS, absDir)
	if err != nil || wantRel == "." || wantRel == ".." || strings.HasPrefix(wantRel, ".."+string(filepath.Separator)) || filepath.IsAbs(wantRel) {
		return fmt.Errorf("storage directory %s escapes %s: %w", dir, absNS, fs.ErrPermission)
	}

	nsPath := filepath.Join(base, namespace)
	if _, err := os.Lstat(nsPath); errors.Is(err, fs.ErrNotExist) {
		if _, derr := os.Lstat(dir); derr == nil {
			return fmt.Errorf("storage directory %s lies outside absent root %s: %w", dir, nsPath, fs.ErrPermission)
		} else if !errors.Is(derr, fs.ErrNotExist) {
			return fmt.Errorf("inspect storage directory %s: %w", dir, derr)
		}
		return nil
	} else if err != nil {
		return err
	}
	baseRoot, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer baseRoot.Close()
	nsRoot, err := baseRoot.OpenRoot(namespace)
	if err != nil {
		return err
	}
	defer nsRoot.Close()
	realRoot, err := filepath.EvalSymlinks(nsPath)
	if err != nil {
		return fmt.Errorf("resolve storage root %s: %w", nsPath, err)
	}

	info, err := lstatStorageDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if _, rerr := lstatUnderStorageRoot(nsRoot, wantRel); rerr == nil {
			return fmt.Errorf("storage directory %s disagrees with root %s: %w", dir, nsPath, fs.ErrPermission)
		} else if !errors.Is(rerr, fs.ErrNotExist) {
			return fmt.Errorf("inspect storage directory %s under %s: %w", dir, nsPath, rerr)
		}

		parts := strings.Split(wantRel, string(filepath.Separator))
		for i := 1; i < len(parts); i++ {
			prefix := filepath.Join(parts[:i]...)
			pi, perr := lstatUnderStorageRoot(nsRoot, prefix)
			if errors.Is(perr, fs.ErrNotExist) {
				break
			}
			if perr != nil {
				return fmt.Errorf("inspect storage directory %s under %s: %w", dir, nsPath, perr)
			}
			if pi.Mode()&os.ModeSymlink != 0 {
				ti, terr := statUnderStorageRoot(nsRoot, prefix)
				if errors.Is(terr, fs.ErrNotExist) {
					break
				}
				if terr != nil {
					return fmt.Errorf("inspect storage directory %s under %s: %w", dir, nsPath, terr)
				}
				pi = ti
			}
			if !pi.IsDir() {
				return fmt.Errorf("storage path %s passes through %s, which is not a folder: %w", dir, prefix, fs.ErrInvalid)
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("storage directory %s links outside %s: %w", dir, base, fs.ErrPermission)
	}
	if _, rerr := os.Readlink(dir); rerr == nil {
		return fmt.Errorf("storage directory %s links outside %s: %w", dir, base, fs.ErrPermission)
	}
	if !info.IsDir() {
		return fmt.Errorf("storage path %s is not a directory: %w", dir, fs.ErrInvalid)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("resolve storage directory %s: %w", dir, err)
	}
	rel, err := filepath.Rel(realRoot, realDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("storage directory %s escapes %s: %w", dir, realRoot, fs.ErrPermission)
	}
	leafInfo, err := nsRoot.Lstat(rel)
	if err != nil {
		return fmt.Errorf("verify storage directory %s under %s: %w", dir, nsPath, fs.ErrPermission)
	}
	if isRootLink(nsRoot, rel, leafInfo) || !leafInfo.IsDir() || !os.SameFile(info, leafInfo) {
		return fmt.Errorf("storage directory %s is not contained under %s: %w", dir, nsPath, fs.ErrPermission)
	}
	return nil
}

func HasRealLegacyDir(base, id string) (bool, error) {
	legacy := PluginLegacyDir(base, id)
	if legacy == "" {
		return false, nil
	}
	info, err := os.Lstat(legacy)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	if _, err := os.Readlink(legacy); err == nil {
		return false, nil
	}
	return info.IsDir(), nil
}

func ResolveLegacyDirOwner(base, id string, hasInventory bool, verifiedInstalled, extraClaimants []string) (LegacyDirStatus, error) {
	hasReal, err := HasRealLegacyDir(base, id)
	if err != nil {
		return LegacyDirAbsent, err
	}
	if !hasReal {
		return LegacyDirAbsent, nil
	}
	legacy := PluginLegacyDir(base, id)
	if !hasInventory {
		return LegacyDirUnowned, fmt.Errorf("legacy directory %s requires the verified installed-package inventory: %w", legacy, fs.ErrPermission)
	}
	tok := sanitizeToken(id)
	found := false
	for _, other := range verifiedInstalled {
		if other == id {
			found = true
		}
		if other != "" && other != id && sanitizeToken(other) == tok {
			return LegacyDirAmbiguous, fmt.Errorf("legacy directory %s is also claimed by %s: %w", legacy, other, fs.ErrExist)
		}
	}
	for _, other := range extraClaimants {
		if other != "" && other != id && sanitizeToken(other) == tok {
			return LegacyDirAmbiguous, fmt.Errorf("legacy directory %s is also claimed by %s: %w", legacy, other, fs.ErrExist)
		}
	}
	if !found {
		return LegacyDirUnowned, fmt.Errorf("legacy directory %s cannot be attributed to %s (absent from verified installed packages): %w", legacy, id, fs.ErrPermission)
	}
	return LegacyDirOwned, nil
}

func RemoveOwnCompatLink(base, id string) error {
	legacy := PluginLegacyDir(base, id)
	dest := PluginStorageDir(base, id)
	if legacy == "" || dest == "" {
		return nil
	}
	target, err := os.Readlink(legacy)
	if err != nil {
		return nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(base, target)
	}
	cleanTarget := filepath.Clean(target)
	cleanDest := filepath.Clean(dest)
	own := cleanTarget == cleanDest
	if !own {
		if filepath.Base(filepath.Dir(cleanTarget)) == ".by-id" &&
			strings.EqualFold(filepath.Base(cleanTarget), filepath.Base(cleanDest)) {
			if realBase, rerr := filepath.EvalSymlinks(base); rerr == nil {
				if filepath.Clean(filepath.Join(realBase, ".by-id", filepath.Base(cleanDest))) == cleanTarget {
					own = true
				}
			}
		}
	}
	if !own {
		return nil
	}
	if err := os.Remove(legacy); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return atomicfile.SyncDir(base)
}

func pluginLegacyReadPath(base, id, selected string) string {
	if base == "" || selected == "" {
		return ""
	}
	root := pluginStorageDir(base, id)
	rel, err := filepath.Rel(root, selected)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return ""
	}

	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return ""
	}
	legacy := filepath.Join(realBase, sanitizeToken(id))
	current, err := os.Stat(root)
	if err != nil {
		return ""
	}
	old, err := os.Stat(legacy)
	if err != nil || !os.SameFile(current, old) {
		return ""
	}
	return filepath.Join(legacy, rel)
}

type StorageUpgradeError struct {
	PluginID, Legacy, Destination, Reason string
	Cause                                 error
}

func (e *StorageUpgradeError) Error() string {
	return fmt.Sprintf("plugin %s: storage upgrade %s -> %s: %s: %v", e.PluginID, e.Legacy, e.Destination, e.Reason, e.Cause)
}
func (e *StorageUpgradeError) Unwrap() error { return e.Cause }

func (o *Options) upgradeStorageDir(ctx context.Context, base, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if base != "" && o.StorageUpgradeReady != nil {
		if _, err := os.Lstat(pluginStorageDir(base, id)); errors.Is(err, fs.ErrNotExist) {
			if err := o.StorageUpgradeReady(); err != nil {
				return "", &StorageUpgradeError{PluginID: id, Legacy: filepath.Join(base, sanitizeToken(id)), Destination: pluginStorageDir(base, id), Reason: "wait for host recovery to settle", Cause: err}
			}
		}
	}
	return upgradePluginDir(ctx, base, id, o.LegacyStorageOwners)
}

func upgradePluginDir(ctx context.Context, base, id string, owners func(context.Context) ([]string, error)) (string, error) {
	return upgradePluginDirWith(ctx, base, id, owners, atomicfile.Rename, atomicfile.SyncDir)
}

func upgradePluginDirWith(ctx context.Context, base, id string, owners func(context.Context) ([]string, error),
	rename func(string, string) error, syncDir func(string) error) (string, error) {
	if base == "" {
		return "", nil
	}
	if !packagefmt.ValidManifestID(id) {
		return "", &StorageUpgradeError{PluginID: id, Reason: "invalid manifest ID", Cause: fs.ErrInvalid}
	}
	legacy := filepath.Join(base, sanitizeToken(id))
	dest := pluginStorageDir(base, id)
	refuse := func(why string, err error) (string, error) {
		return "", &StorageUpgradeError{PluginID: id, Legacy: legacy, Destination: dest, Reason: why, Cause: err}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	var installed []string
	if _, oldErr := os.Lstat(legacy); oldErr == nil && owners != nil {
		if _, newErr := os.Lstat(dest); errors.Is(newErr, fs.ErrNotExist) {
			var err error
			installed, err = owners(ctx)
			if err != nil {
				return refuse("verify installed ownership", err)
			}
		}
	}

	release, err := lockRoot(ctx, legacy)
	if err != nil {
		return "", err
	}
	defer release()
	_, oldErr := os.Lstat(legacy)
	_, newErr := os.Lstat(dest)
	if oldErr != nil && !errors.Is(oldErr, fs.ErrNotExist) {
		return refuse("inspect legacy directory", oldErr)
	}
	if newErr != nil && !errors.Is(newErr, fs.ErrNotExist) {
		return refuse("inspect destination", newErr)
	}

	foreignAlias := false
	ownAlias := false
	if oldErr == nil {
		if target, err := os.Readlink(legacy); err == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(base, target)
			}
			namespace, nsErr := os.Stat(filepath.Join(base, ".by-id"))
			parent, parentErr := os.Stat(filepath.Dir(target))
			if nsErr == nil && parentErr == nil && os.SameFile(namespace, parent) && reHex64.MatchString(strings.ToLower(filepath.Base(target))) {
				if _, err := os.Stat(target); err != nil {
					return refuse("compatibility link points to unavailable storage", err)
				}
				foreignAlias = !strings.EqualFold(filepath.Base(target), filepath.Base(dest))
				ownAlias = !foreignAlias
				if foreignAlias {
					oldErr = fs.ErrNotExist
				}
			}
		}
	}
	finish := func() (string, error) {
		if !foreignAlias {

			if target, err := os.Readlink(legacy); err == nil && !ownAlias {
				if !filepath.IsAbs(target) {
					target = filepath.Join(base, target)
				}
				if filepath.Clean(target) != filepath.Clean(dest) {
					if err := os.Remove(legacy); err != nil {
						return refuse("replace legacy directory link", err)
					}
				}
			}
			if _, err := os.Lstat(legacy); errors.Is(err, fs.ErrNotExist) {
				if err := atomicfile.LinkDir(dest, legacy); err != nil {
					return refuse("restore the legacy reader's directory link", err)
				}
			} else if err != nil {
				return refuse("inspect compatibility link", err)
			}
		}
		idPath := dest + ".id"
		wantID := []byte(id + "\n")
		if cur, rerr := os.ReadFile(idPath); rerr != nil || string(cur) != string(wantID) {
			published, werr := atomicfile.WriteReplace(idPath, wantID, 0o600)
			if werr != nil {
				if published {
					return refuse("sync storage owner id after publish", werr)
				}
				return refuse("record storage owner id", werr)
			}
		}
		if err := syncDir(filepath.Dir(dest)); err != nil {
			return refuse("sync destination parent", err)
		}
		if err := syncDir(base); err != nil {
			return refuse("sync legacy parent", err)
		}
		return dest, nil
	}
	if newErr == nil {
		newInfo, err := os.Stat(dest)
		if err != nil {
			return refuse("resolve destination directory", err)
		}
		if !newInfo.IsDir() {
			return refuse("destination is not a directory", fs.ErrInvalid)
		}
		if oldErr == nil {
			oldTarget, err := os.Stat(legacy)
			if err != nil || !os.SameFile(oldTarget, newInfo) {
				return refuse("both locations exist; refusing to merge or overwrite", fs.ErrExist)
			}
		}

		return finish()
	}
	if oldErr == nil {

		oldInfo, err := os.Stat(legacy)
		if err != nil {
			return refuse("resolve legacy directory", err)
		}
		if !oldInfo.IsDir() {
			return refuse("legacy path is not a directory", fs.ErrInvalid)
		}
		if owners == nil {
			return refuse("legacy ownership needs the verified installed-package inventory", fs.ErrPermission)
		}
		found := false
		for _, other := range installed {
			if other == id {
				found = true
			}
			if other != id && sanitizeToken(other) == sanitizeToken(id) {
				return refuse("legacy directory is also claimed by "+other, fs.ErrExist)
			}
		}
		if !found {
			return refuse("plugin is absent from the verified installed-package inventory", fs.ErrPermission)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return refuse("create storage namespace", err)
	}
	if oldErr == nil {
		if target, linkErr := os.Readlink(legacy); linkErr == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(base, target)
			}
			if err := atomicfile.LinkDir(target, dest); err != nil {
				return refuse("preserve linked legacy directory", err)
			}
		} else {
			if err := rename(legacy, dest); err != nil {
				return refuse("rename legacy directory (no data was reset)", err)
			}
		}
	} else if err := os.Mkdir(dest, 0o700); err != nil {
		return refuse("create private directory", err)
	}
	return finish()
}

func RetireUninstalledSlotMaterial(base string, installed []string) ([]string, error) {
	held := filepath.Join(base, ".by-id")
	entries, err := os.ReadDir(held)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	referenced := map[string]bool{}
	for _, id := range installed {
		referenced[filepath.Base(pluginStorageDir(base, id))] = true
	}
	var removed []string
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || referenced[e.Name()] {
			continue
		}
		dir := filepath.Join(held, e.Name())
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, err)
			continue
		}
		_ = os.Remove(dir + ".id")
		removed = append(removed, dir)
	}
	return removed, errors.Join(errs...)
}

func openPluginDataRoots(base string) (baseRoot, nsRoot *os.Root, err error) {
	baseInfo, err := os.Lstat(base)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if baseInfo.Mode()&os.ModeSymlink != 0 || !baseInfo.IsDir() {
		return nil, nil, fmt.Errorf("plugin data root %s is redirected or is not a directory", base)
	}
	if _, rerr := os.Readlink(base); rerr == nil {
		return nil, nil, fmt.Errorf("plugin data root %s is redirected", base)
	}
	baseRoot, err = os.OpenRoot(base)
	if err != nil {
		return nil, nil, err
	}
	nsInfo, err := baseRoot.Lstat(".by-id")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return baseRoot, nil, nil
		}
		baseRoot.Close()
		return nil, nil, err
	}
	if nsInfo.Mode()&os.ModeSymlink != 0 || !nsInfo.IsDir() {
		baseRoot.Close()
		return nil, nil, fmt.Errorf("plugin data namespace %s is redirected or is not a directory", filepath.Join(base, ".by-id"))
	}
	if _, rerr := baseRoot.Readlink(".by-id"); rerr == nil {
		baseRoot.Close()
		return nil, nil, fmt.Errorf("plugin data namespace %s is redirected", filepath.Join(base, ".by-id"))
	}
	nsRoot, err = baseRoot.OpenRoot(".by-id")
	if err != nil {
		baseRoot.Close()
		return nil, nil, err
	}
	return baseRoot, nsRoot, nil
}

func isRootLink(root *os.Root, name string, fi fs.FileInfo) bool {
	if fi.Mode()&os.ModeSymlink != 0 {
		return true
	}
	_, err := root.Readlink(name)
	return err == nil
}

func pluginDataUsageInRoot(nsRoot *os.Root, leaf string) (files int, bytes int64, err error) {
	fi, err := nsRoot.Lstat(leaf)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	if isRootLink(nsRoot, leaf, fi) {
		return 1, 0, nil
	}
	if !fi.IsDir() {
		return 1, fi.Size(), nil
	}
	err = fs.WalkDir(nsRoot.FS(), leaf, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		files++
		if d.Type().IsRegular() {
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes, err
}

func PluginDataUsage(base, id string) (files int, bytes int64, err error) {
	if base == "" || !packagefmt.ValidManifestID(id) {
		return 0, 0, nil
	}
	baseRoot, nsRoot, err := openPluginDataRoots(base)
	if err != nil {
		return 0, 0, err
	}
	if baseRoot != nil {
		defer baseRoot.Close()
	}
	if nsRoot == nil {
		return 0, 0, nil
	}
	defer nsRoot.Close()
	return pluginDataUsageInRoot(nsRoot, PluginStorageLeaf(id))
}

func PluginDataLeafUsage(base, leaf string) (files int, bytes int64, err error) {
	leaf = strings.ToLower(strings.TrimSpace(leaf))
	if base == "" || !reHex64.MatchString(leaf) {
		return 0, 0, nil
	}
	baseRoot, nsRoot, err := openPluginDataRoots(base)
	if err != nil {
		return 0, 0, err
	}
	if baseRoot != nil {
		defer baseRoot.Close()
	}
	if nsRoot == nil {
		return 0, 0, nil
	}
	defer nsRoot.Close()
	return pluginDataUsageInRoot(nsRoot, leaf)
}

func matchAliasID(aliasName, targetHex string) (string, bool) {
	if packagefmt.ValidManifestID(aliasName) && strings.EqualFold(PluginStorageLeaf(aliasName), targetHex) {
		return aliasName, true
	}
	var pos []int
	for i := 0; i < len(aliasName); i++ {
		if aliasName[i] == '_' {
			pos = append(pos, i)
		}
	}
	const maxUnderscores = 12
	if len(pos) == 0 || len(pos) > maxUnderscores {
		return "", false
	}
	buf := []byte(aliasName)
	for mask := 1; mask < (1 << len(pos)); mask++ {
		copy(buf, aliasName)
		for bit, idx := range pos {
			if mask&(1<<bit) != 0 {
				buf[idx] = '.'
			}
		}
		cand := string(buf)
		if packagefmt.ValidManifestID(cand) && strings.EqualFold(PluginStorageLeaf(cand), targetHex) {
			return cand, true
		}
	}
	return "", false
}

type PluginDataScan struct {
	IDs             []string
	Leaves          []string
	OrphanMarkerIDs []string
	MarkerErrors    []string
}

func verifyPluginDataMarker(nsRoot *os.Root, markerName, leafHex string) (string, error) {
	fi, err := nsRoot.Lstat(markerName)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("owner marker is not a regular file")
	}
	raw, err := nsRoot.ReadFile(markerName)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(raw))
	if !packagefmt.ValidManifestID(id) || !strings.EqualFold(PluginStorageLeaf(id), leafHex) {
		return "", fmt.Errorf("owner marker does not match leaf digest")
	}
	return id, nil
}

func ScanPluginData(base string) (PluginDataScan, error) {
	if base == "" {
		return PluginDataScan{}, nil
	}
	baseRoot, nsRoot, err := openPluginDataRoots(base)
	if err != nil {
		return PluginDataScan{}, err
	}
	if baseRoot != nil {
		defer baseRoot.Close()
	}
	if nsRoot == nil {
		return PluginDataScan{}, nil
	}
	defer nsRoot.Close()

	nsDir, err := nsRoot.Open(".")
	if err != nil {
		return PluginDataScan{}, err
	}
	nsEntries, err := nsDir.ReadDir(-1)
	nsDir.Close()
	if err != nil {
		return PluginDataScan{}, err
	}
	presentHex := map[string]bool{}
	for _, e := range nsEntries {
		name := strings.ToLower(e.Name())
		if reHex64.MatchString(name) {
			presentHex[name] = true
		}
	}

	foundByHex := map[string]string{}
	orphanMarkers := map[string]bool{}
	var markerErrs []string
	for _, e := range nsEntries {
		name := e.Name()
		hexPart, ok := strings.CutSuffix(name, ".id")
		if !ok {
			continue
		}
		hexLower := strings.ToLower(hexPart)
		if !reHex64.MatchString(hexLower) {
			continue
		}
		id, verr := verifyPluginDataMarker(nsRoot, name, hexLower)
		if verr != nil {
			markerErrs = append(markerErrs, fmt.Sprintf("%s: %v", name, verr))
			continue
		}
		foundByHex[hexLower] = id
		if !presentHex[hexLower] {
			orphanMarkers[id] = true
		}
	}

	baseDir, err := baseRoot.Open(".")
	if err != nil {
		return PluginDataScan{}, err
	}
	baseEntries, err := baseDir.ReadDir(-1)
	baseDir.Close()
	if err != nil {
		return PluginDataScan{}, err
	}
	nsInfo, err := baseRoot.Lstat(".by-id")
	if err != nil {
		return PluginDataScan{}, err
	}
	for _, e := range baseEntries {
		name := e.Name()
		if name == ".by-id" {
			continue
		}
		target, rerr := baseRoot.Readlink(name)
		if rerr != nil {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(base, target)
		}
		parentInfo, perr := os.Stat(filepath.Dir(target))
		if perr != nil || !os.SameFile(nsInfo, parentInfo) {
			continue
		}
		targetHex := strings.ToLower(filepath.Base(target))
		if !presentHex[targetHex] || foundByHex[targetHex] != "" {
			continue
		}
		if id, ok := matchAliasID(name, targetHex); ok {
			foundByHex[targetHex] = id
		}
	}

	ids := make([]string, 0, len(foundByHex))
	for _, id := range foundByHex {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	leaves := make([]string, 0, len(presentHex))
	for leaf := range presentHex {
		leaves = append(leaves, leaf)
	}
	sort.Strings(leaves)
	orphanIDs := make([]string, 0, len(orphanMarkers))
	for id := range orphanMarkers {
		orphanIDs = append(orphanIDs, id)
	}
	sort.Strings(orphanIDs)
	sort.Strings(markerErrs)
	return PluginDataScan{IDs: ids, Leaves: leaves, OrphanMarkerIDs: orphanIDs, MarkerErrors: markerErrs}, nil
}

type PluginDataSyncTarget struct {
	baseInfo os.FileInfo
	nsInfo   os.FileInfo
}

func (t *PluginDataSyncTarget) SameAs(other *PluginDataSyncTarget) bool {
	if t == nil || other == nil || t.baseInfo == nil || t.nsInfo == nil || other.baseInfo == nil || other.nsInfo == nil {
		return false
	}
	return os.SameFile(t.baseInfo, other.baseInfo) && os.SameFile(t.nsInfo, other.nsInfo)
}

func statRootDir(root *os.Root) (os.FileInfo, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.Stat()
}

func capturePluginDataSyncTarget(baseRoot, nsRoot *os.Root) (*PluginDataSyncTarget, error) {
	baseInfo, err := statRootDir(baseRoot)
	if err != nil {
		return nil, err
	}
	nsInfo, err := statRootDir(nsRoot)
	if err != nil {
		return nil, err
	}
	return &PluginDataSyncTarget{baseInfo: baseInfo, nsInfo: nsInfo}, nil
}

func PluginDataSyncTargetFor(base string) (*PluginDataSyncTarget, error) {
	if base == "" {
		return nil, errors.New("plugin data sync target: storage directory is not configured")
	}
	baseRoot, nsRoot, err := openPluginDataRoots(base)
	if err != nil {
		return nil, err
	}
	if baseRoot == nil {
		return nil, fmt.Errorf("plugin data sync target: %s is unavailable: %w", base, fs.ErrNotExist)
	}
	defer baseRoot.Close()
	if nsRoot == nil {
		return nil, fmt.Errorf("plugin data sync target: %s is unavailable: %w", filepath.Join(base, ".by-id"), fs.ErrNotExist)
	}
	defer nsRoot.Close()
	return capturePluginDataSyncTarget(baseRoot, nsRoot)
}

type PluginDataRemoval struct {
	Files              int
	Bytes              int64
	RemainingFiles     int
	RemainingBytes     int64
	DataRemoved        bool
	PartialDataRemoval bool
	MarkerRemoved      bool
	Synced             bool
	SyncFailed         bool
	SyncTarget         *PluginDataSyncTarget
}

var (
	removePluginDataTree        = func(nsRoot *os.Root, leaf string) error { return nsRoot.RemoveAll(leaf) }
	removePluginDataOwnerMarker = func(nsRoot *os.Root, name string) error { return nsRoot.Remove(name) }
	syncPluginDataRoot          = atomicfile.SyncRoot
)

func RemovePluginData(ctx context.Context, base, id string) (PluginDataRemoval, error) {
	return removePluginData(ctx, base, id, false)
}

func RemovePluginDataMarkerOnly(ctx context.Context, base, id string) (PluginDataRemoval, error) {
	return removePluginData(ctx, base, id, true)
}

func SyncPluginDataDir(base string) error {
	return SyncPluginDataDirForTarget(base, nil)
}

func SyncPluginDataDirForTarget(base string, expected *PluginDataSyncTarget) error {
	if base == "" {
		return errors.New("sync plugin data directory: storage directory is not configured")
	}
	baseRoot, nsRoot, err := openPluginDataRoots(base)
	if err != nil {
		return err
	}
	if baseRoot == nil {
		return fmt.Errorf("sync plugin data directory: %s is unavailable: %w", base, fs.ErrNotExist)
	}
	defer baseRoot.Close()
	if nsRoot == nil {
		return fmt.Errorf("sync plugin data directory .by-id: %s is unavailable: %w", filepath.Join(base, ".by-id"), fs.ErrNotExist)
	}
	defer nsRoot.Close()
	if expected != nil {
		got, err := capturePluginDataSyncTarget(baseRoot, nsRoot)
		if err != nil {
			return fmt.Errorf("sync plugin data directory: inspect validated directory: %w", err)
		}
		if !expected.SameAs(got) {
			return fmt.Errorf("sync plugin data directory: %s has been replaced since the failed sync", base)
		}
	}
	if serr := syncPluginDataRoot(nsRoot); serr != nil {
		return fmt.Errorf("sync plugin data directory .by-id: %w", serr)
	}
	if serr := syncPluginDataRoot(baseRoot); serr != nil {
		return fmt.Errorf("sync plugin data directory: %w", serr)
	}
	return nil
}

func removePluginData(ctx context.Context, base, id string, markerOnly bool) (res PluginDataRemoval, err error) {
	if base == "" {
		return res, errors.New("remove plugin data: storage directory is not configured")
	}
	if !packagefmt.ValidManifestID(id) {
		return res, fmt.Errorf("remove plugin data: invalid plugin id %q", id)
	}
	aliasName := sanitizeToken(id)
	legacy := filepath.Join(base, aliasName)
	leaf := PluginStorageLeaf(id)
	dest := filepath.Join(base, ".by-id", leaf)

	release, err := lockRoot(ctx, legacy)
	if err != nil {
		return res, err
	}
	defer release()

	baseRoot, nsRoot, err := openPluginDataRoots(base)
	if err != nil {
		return res, err
	}
	if baseRoot != nil {
		defer baseRoot.Close()
	}
	if nsRoot == nil {
		return res, nil
	}
	defer nsRoot.Close()
	syncTarget, err := capturePluginDataSyncTarget(baseRoot, nsRoot)
	if err != nil {
		return res, fmt.Errorf("inspect plugin data directory identity: %w", err)
	}

	if markerOnly {
		if _, lerr := nsRoot.Lstat(leaf); lerr == nil {
			return res, fmt.Errorf("remove plugin data owner marker refused: data directory for %s has returned on disk; refresh and confirm full data removal instead", id)
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return res, fmt.Errorf("inspect plugin data directory before marker removal: %w", lerr)
		}
	} else {
		files, bytes, err := pluginDataUsageInRoot(nsRoot, leaf)
		if err != nil {
			return res, err
		}

		if target, linkErr := baseRoot.Readlink(aliasName); linkErr == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(base, target)
			}
			sameDest := filepath.Clean(target) == filepath.Clean(dest)
			if !sameDest {
				nsInfo, nsErr := baseRoot.Lstat(".by-id")
				parentInfo, parentErr := os.Stat(filepath.Dir(target))
				sameDest = nsErr == nil && parentErr == nil && os.SameFile(nsInfo, parentInfo) &&
					strings.EqualFold(filepath.Base(target), leaf)
			}
			if sameDest {
				if rerr := baseRoot.Remove(aliasName); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
					return res, fmt.Errorf("remove plugin data compatibility link: %w", rerr)
				}
			}
		}

		if fi, lerr := nsRoot.Lstat(leaf); lerr == nil {
			if isRootLink(nsRoot, leaf, fi) {

				if rerr := nsRoot.Remove(leaf); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
					return res, fmt.Errorf("remove plugin data link: %w", rerr)
				}
			} else {
				if rerr := removePluginDataTree(nsRoot, leaf); rerr != nil {
					res.PartialDataRemoval = true
					if remFiles, remBytes, uerr := pluginDataUsageInRoot(nsRoot, leaf); uerr == nil {
						res.RemainingFiles = remFiles
						res.RemainingBytes = remBytes
						if files > remFiles {
							res.Files = files - remFiles
						}
						if bytes > remBytes {
							res.Bytes = bytes - remBytes
						}
					}
					_ = syncPluginDataRoot(nsRoot)
					_ = syncPluginDataRoot(baseRoot)
					return res, fmt.Errorf("remove plugin data directory (incomplete): %w", rerr)
				}
			}
			res.Files = files
			res.Bytes = bytes
			res.DataRemoved = true
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return res, lerr
		}
	}

	markerName := leaf + ".id"
	if _, merr := nsRoot.Lstat(markerName); merr == nil {
		if markerOnly {
			ownerID, verr := verifyPluginDataMarker(nsRoot, markerName, leaf)
			if verr != nil {
				return res, fmt.Errorf("remove plugin data owner marker refused: %s: %w", markerName, verr)
			}
			if ownerID != id {
				return res, fmt.Errorf("remove plugin data owner marker refused: %s does not match plugin %s", markerName, id)
			}
		}
		if rerr := removePluginDataOwnerMarker(nsRoot, markerName); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {

			_ = syncPluginDataRoot(nsRoot)
			_ = syncPluginDataRoot(baseRoot)
			return res, fmt.Errorf("remove plugin data owner marker: %w", rerr)
		}
		res.MarkerRemoved = true
	} else if !errors.Is(merr, fs.ErrNotExist) {
		return res, fmt.Errorf("inspect plugin data owner marker: %w", merr)
	}

	if serr := syncPluginDataRoot(nsRoot); serr != nil {
		res.SyncFailed = true
		res.SyncTarget = syncTarget
		return res, fmt.Errorf("sync plugin data directory .by-id: %w", serr)
	}
	if serr := syncPluginDataRoot(baseRoot); serr != nil {
		res.SyncFailed = true
		res.SyncTarget = syncTarget
		return res, fmt.Errorf("sync plugin data directory: %w", serr)
	}
	res.Synced = true
	res.SyncTarget = syncTarget
	return res, nil
}
