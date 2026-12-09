package updates

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

func (c *Checker) Apply(ctx context.Context) error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate running binary: %w", err)
	}
	return c.applyTo(ctx, exePath)
}

func (c *Checker) applyTo(ctx context.Context, exePath string) error {

	if !c.applying.CompareAndSwap(false, true) {
		return ErrAlreadyApplying
	}
	defer c.applying.Store(false)

	tgt, err := targetOf(exePath)
	if err != nil {
		return err
	}
	owner, err := ownerOf(c.dataDir)
	if err != nil {
		return fmt.Errorf("name this identity's data directory for the update record: %w", err)
	}

	if c.state.Snapshot("").NeedsRestart || unretiredSwap(c.dataDir) || tgt.claimedBy(owner) {
		return ErrUpdatePending
	}

	available := c.state.Available()
	if available == "" {
		return fmt.Errorf("no update available")
	}

	if err := tgt.refusedHere(available); err != nil {
		return err
	}

	if err := tgt.belowHighest(available); err != nil {
		return err
	}

	list, pinned, ok := c.platformTrust()
	if !ok {
		return fmt.Errorf("no platform_release root pinned — cannot verify updates")
	}

	assetName := assetName(available)
	if tgt.bundle {
		assetName = bundleAssetName(available)
	}

	c.mu.Lock()
	release := c.cachedRelease
	c.mu.Unlock()
	if release == nil {
		return fmt.Errorf("no cached release — run Check first")
	}
	if err := c.sameSource(release); err != nil {
		return err
	}

	archiveURL, sigURL, delegated, err := findReleaseAssets(release, assetName)
	if err != nil {
		if tgt.bundle {

			return fmt.Errorf("%w (%v)", errBareBinaryIntoBundle(tgt.path), err)
		}
		return fmt.Errorf("find assets: %w", err)
	}

	archiveBytes, auth, err := c.verifiedArchive(ctx, tgt, release, archiveURL, sigURL, delegated, assetName, available, list, pinned)
	if err != nil {
		return err
	}

	c.afterVerified()

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("update not installed: %w", err)
	}

	lastLookAt := c.clockNow()
	if err := checkAuthRevocation(c.revocationRootsAt(list, pinned, lastLookAt), artifactKindReleaseSig, auth); err != nil {
		return fmt.Errorf("update not installed: release REFUSED at the last look: %w", err)
	}
	handled, already, err := applyIfBundle(tgt, archiveBytes, c.dataDir, owner, available)
	if err != nil {
		return fmt.Errorf("bundle update: %w", err)
	}
	if !handled {
		if already, err = installBinary(tgt, archiveBytes, c.dataDir, owner, available); err != nil {
			return err
		}
	}

	c.state.setInstalled(available)
	if already {
		logsink.Info("updates.decision", "%s is already the image on disk — nothing replaced, nothing backed up; restart to apply", available)
		return nil
	}
	logsink.Info("updates.end", "installed %s — restart to apply", available)
	return nil
}

func (c *Checker) verifiedArchive(ctx context.Context, tgt target, release *githubRelease, archiveURL, sigURL string, delegated bool, assetName, available string, list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope) ([]byte, verifiedAuth, error) {

	archiveBytes, err := c.download(ctx, release.source, archiveURL)
	if err != nil {
		return nil, verifiedAuth{}, fmt.Errorf("download archive: %w", err)
	}

	sigBytes, err := c.download(ctx, release.source, sigURL)
	if err != nil {
		return nil, verifiedAuth{}, fmt.Errorf("download signature: %w", err)
	}

	checkAt := c.clockNow()
	archiveHash := sha256hex(archiveBytes)
	hostPlatform, hostArch := hostTarget()
	auth, err := verifyReleaseAuth(artifactKindReleaseSig, sigBytes, list, pinned, checkAt, delegated)
	if err == nil {
		err = checkReleaseBinding(auth.Payload, archiveHash, available, hostPlatform, hostArch)
	}
	if err != nil {
		return nil, verifiedAuth{}, fmt.Errorf("signature verification REFUSED: %w", err)
	}

	if err := checkAuthRevocation(c.revocationRootsAt(list, pinned, checkAt), artifactKindReleaseSig, auth); err != nil {
		return nil, verifiedAuth{}, fmt.Errorf("release REFUSED: %w", err)
	}

	logsink.Info("updates.decision", "signature verified for %s (hash %s)", assetName, archiveHash[:12])
	verified := highestVerified{
		Version: available, Platform: hostPlatform, Arch: hostArch, ArchiveSHA256: archiveHash,
		VerifiedAt: checkAt, ReleasePublishedAt: release.PublishedAt,
	}

	if err := tgt.recordVerifiedLocked(ctx, verified); err != nil {
		return nil, verifiedAuth{}, err
	}

	return archiveBytes, auth, nil
}

func (c *Checker) clockNow() time.Time {
	return c.now().UTC()
}

func (c *Checker) platformTrust() (*rootlist.List, *sigenvelope.PublicKeyEnvelope, bool) {
	c.mu.Lock()
	trustFn := c.platformTrustFn
	c.mu.Unlock()
	if trustFn != nil {
		return trustFn()
	}
	if c.platformRoots != nil {
		if l := c.platformRoots(); l != nil {
			return l, nil, true
		}
		return nil, nil, false
	}
	if c.platformRoot == nil {
		return nil, nil, false
	}
	root := c.platformRoot()
	if root == nil {
		return nil, nil, false
	}
	return nil, root, true
}

func (c *Checker) revocationRootsAt(list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, statusAt time.Time) packagefmt.TrustRoots {
	c.mu.Lock()
	held := c.trustSet
	c.mu.Unlock()
	if held != nil {
		if set := held(); set != nil {
			return packagefmt.TrustRoots{
				PlatformRelease: pinned,
				Revocation:      set.BindPlatformReleaseAt(list, pinned, statusAt),
			}
		}
	}
	trustDir := filepath.Join(c.dataDir, "trust")
	statusPath := filepath.Join(trustDir, "aiii_platform_release_status.json")
	if _, err := os.Stat(statusPath); errors.Is(err, os.ErrNotExist) {
		trustDir = ""
	}
	roots, _, err := packagefmt.LoadPlatformReleaseStatusAt(trustDir, list, pinned, statusAt)
	if err != nil {
		return packagefmt.TrustRoots{PlatformRelease: pinned}
	}
	return roots
}

func (c *Checker) lookAtOwnRelease(ctx context.Context) {
	list, pinned, ok := c.platformTrust()
	if !ok || (c.isMobile != nil && c.isMobile()) {
		c.state.setOwn(false, "")
		return
	}
	checkAt := c.clockNow()
	roots := c.revocationRootsAt(list, pinned, checkAt)
	if roots.Revocation.Entries(packagefmt.KeyTypePlatformRelease) == 0 {
		c.state.setOwn(false, "")
		return
	}
	auth, err := c.ownReleaseAuth(ctx, list, pinned, checkAt)
	if err != nil {
		c.state.setOwn(false, err.Error())
		return
	}
	err = checkAuthRevocation(roots, artifactKindReleaseSig, auth)
	var refusal *packagefmt.Error
	switch {
	case err == nil:
		c.state.setOwn(false, "")
	case errors.As(err, &refusal) && refusal.Reason == packagefmt.ReasonTrustPayloadRevoked:
		if snap := c.state.Snapshot(""); !snap.RunningWithdrawn {
			logsink.Warn("updates.decision", "the release this program came from (%s) is withdrawn by its publisher: %v", c.currentVer(), err)
		}
		c.state.setOwn(true, "")
	default:
		c.state.setOwn(false, err.Error())
	}
}

func (c *Checker) ownReleaseAuth(ctx context.Context, list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, checkAt time.Time) (verifiedAuth, error) {
	c.mu.Lock()
	cached := c.ownAuth
	c.mu.Unlock()
	if cached != nil {
		return *cached, nil
	}
	current := c.currentVer()
	own := c.ownRelease
	if own == nil {
		own = func(ctx context.Context) (*githubRelease, error) { return c.fetchRelease(ctx, "tags/v"+current) }
	}
	release, err := own(ctx)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("the release %s could not be read: %w", current, err)
	}
	name := assetName(current)
	if exe, err := os.Executable(); err == nil {
		if tgt, err := targetOf(exe); err == nil && tgt.bundle {
			name = bundleAssetName(current)
		}
	}
	_, sigURL, delegated, err := findReleaseAssets(release, name)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("the release %s does not carry this install's signed asset: %w", current, err)
	}
	sig, err := c.download(ctx, release.source, sigURL)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("the signature of %s could not be fetched: %w", name, err)
	}
	platform, arch := hostTarget()
	auth, err := verifyReleaseAuth(artifactKindReleaseSig, sig, list, pinned, checkAt, delegated)
	if err == nil && (auth.Payload.Version != current || auth.Payload.Platform != platform || auth.Payload.Arch != arch) {
		err = fmt.Errorf("it binds %s %s/%s, this program is %s %s/%s", auth.Payload.Version, auth.Payload.Platform, auth.Payload.Arch, current, platform, arch)
	}
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("the signature of %s is refused: %w", name, err)
	}
	copyAuth := auth
	c.mu.Lock()
	c.ownAuth = &copyAuth
	c.mu.Unlock()
	return auth, nil
}

func (c *Checker) SetTrustSet(held func() *packagefmt.RevocationStatusSet) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trustSet = held
}
