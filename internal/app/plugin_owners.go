package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type pluginSubjectTarget struct {
	Tier        packagefmt.Tier
	PublisherID string
	PackageHash string
	Subject     string
}

const platformDisplayPublisher = "AII OS"

func isPlatformRelease(tier packagefmt.Tier, publisherID string) bool {
	return tier == packagefmt.TierT3 && tier.PublisherProven() && publisherID == ""
}

func isCertifiedPublisher(tier packagefmt.Tier, publisherID string) bool {
	return tier != packagefmt.TierT3 && tier.PublisherProven() && publisherID != ""
}

func pluginSubject(tier packagefmt.Tier, publisherID, packageHash string) string {
	if isPlatformRelease(tier, publisherID) {
		return "plat:t3"
	}
	if isCertifiedPublisher(tier, publisherID) {
		return "pub:" + publisherID
	}
	if !tier.PublisherProven() && packageHash != "" {
		return "t0:" + packageHash
	}
	return ""
}

func pluginSubjectOf(ap *pluginhost.ActivePlugin) string {
	if ap == nil {
		return ""
	}
	return pluginSubject(ap.Tier, ap.PublisherID, ap.PackageHash)
}

func pluginTargetOf(ap *pluginhost.ActivePlugin) (pluginSubjectTarget, bool) {
	if ap == nil {
		return pluginSubjectTarget{}, false
	}
	sub := pluginSubject(ap.Tier, ap.PublisherID, ap.PackageHash)
	if sub == "" {
		return pluginSubjectTarget{}, false
	}
	return pluginSubjectTarget{
		Tier:        ap.Tier,
		PublisherID: ap.PublisherID,
		PackageHash: ap.PackageHash,
		Subject:     sub,
	}, true
}

func recordSubject(rec *store.PluginOwnerRecord) string {
	if rec == nil || rec.Unowned {
		return ""
	}
	if rec.DataPlatform {
		return "plat:t3"
	}
	if rec.DataPublisher != "" {
		return "pub:" + rec.DataPublisher
	}
	if rec.DataPackageHash != "" {
		return "t0:" + rec.DataPackageHash
	}
	return ""
}

func validPluginSubject(s string) bool {
	if s == "plat:t3" {
		return true
	}
	var body string
	switch {
	case strings.HasPrefix(s, "pub:"):
		body = s[len("pub:"):]
	case strings.HasPrefix(s, "t0:"):
		body = s[len("t0:"):]
	default:
		return false
	}
	if body == "" {
		return false
	}
	for _, r := range body {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func setRecordDataOwner(rec *store.PluginOwnerRecord, tier packagefmt.Tier, publisherID, packageHash string) {
	if isPlatformRelease(tier, publisherID) {
		rec.DataPlatform = true
		rec.DataPublisher = ""
		rec.DataPackageHash = ""
	} else if isCertifiedPublisher(tier, publisherID) {
		rec.DataPlatform = false
		rec.DataPublisher = publisherID
		rec.DataPackageHash = ""
	} else if packageHash != "" {
		rec.DataPlatform = false
		rec.DataPublisher = ""
		rec.DataPackageHash = packageHash
	}
}

func clearUpgradeEligibility(book *store.PluginOwnersBook, id string) bool {
	dirty := false
	if _, ok := book.UpgradeSlots[id]; ok {
		delete(book.UpgradeSlots, id)
		dirty = true
	}
	if _, ok := book.UpgradePlatform[id]; ok {
		delete(book.UpgradePlatform, id)
		dirty = true
	}
	if _, ok := book.UpgradeT0Hashes[id]; ok {
		delete(book.UpgradeT0Hashes, id)
		dirty = true
	}
	return dirty
}

func standingOwnerFor(target pluginSubjectTarget) store.StandingOwner {
	so := store.StandingOwner{Tier: target.Tier.String()}
	if isPlatformRelease(target.Tier, target.PublisherID) {
		so.PlatformRelease = true
	} else if isCertifiedPublisher(target.Tier, target.PublisherID) {
		so.PublisherID = target.PublisherID
	} else {
		so.PackageHash = target.PackageHash
	}
	return so
}

func standingOwnerMatchesSubject(owner store.StandingOwner, tier packagefmt.Tier, publisherID, packageHash string) bool {
	if owner.Tier == "" || owner.Tier != tier.String() {
		return false
	}
	if isPlatformRelease(tier, publisherID) {
		return owner.PlatformRelease && owner.PublisherID == "" && owner.PackageHash == ""
	}
	if isCertifiedPublisher(tier, publisherID) {
		return !owner.PlatformRelease && owner.PublisherID != "" && owner.PublisherID == publisherID && owner.PackageHash == ""
	}
	return !owner.PlatformRelease && owner.PublisherID == "" && owner.PackageHash != "" && owner.PackageHash == packageHash
}

func standingOwnerMatchesTarget(owner store.StandingOwner, target pluginSubjectTarget) bool {
	return standingOwnerMatchesSubject(owner, target.Tier, target.PublisherID, target.PackageHash)
}

func grantOwnerFor(target pluginSubjectTarget, g broker.Grant) *store.GrantOwner {
	if g.IsAllEmpty() || target.Subject == "" {
		return nil
	}
	digest := g.Digest()
	if digest == "" {
		return nil
	}
	out := &store.GrantOwner{
		Tier:        target.Tier.String(),
		GrantDigest: digest,
	}
	if isPlatformRelease(target.Tier, target.PublisherID) {
		out.PlatformRelease = true
	} else if isCertifiedPublisher(target.Tier, target.PublisherID) {
		out.PublisherID = target.PublisherID
	} else {
		out.PackageHash = target.PackageHash
	}
	return out
}

func grantOwnerSubjectMatches(goOwner *store.GrantOwner, tier packagefmt.Tier, publisherID, packageHash string) bool {
	if goOwner == nil {
		return false
	}
	if isPlatformRelease(tier, publisherID) {
		return goOwner.PlatformRelease && goOwner.PublisherID == "" && goOwner.PackageHash == ""
	}
	if isCertifiedPublisher(tier, publisherID) {
		return !goOwner.PlatformRelease && publisherID != "" && goOwner.PublisherID == publisherID && goOwner.PackageHash == ""
	}
	return !goOwner.PlatformRelease && packageHash != "" && goOwner.PublisherID == "" && goOwner.PackageHash == packageHash
}

func grantOwnerMatches(goOwner *store.GrantOwner, g broker.Grant, tier packagefmt.Tier, publisherID, packageHash string) bool {
	if goOwner == nil || g.IsAllEmpty() {
		return false
	}
	digest := g.Digest()
	if digest == "" || goOwner.GrantDigest != digest {
		return false
	}
	return grantOwnerSubjectMatches(goOwner, tier, publisherID, packageHash)
}

func grantWithheldSentence(priorKind, priorPublisher string, incomingTier packagefmt.Tier, incomingPub string) string {
	incomingLabel := ""
	if isPlatformRelease(incomingTier, incomingPub) {
		incomingLabel = platformDisplayPublisher
	} else if isCertifiedPublisher(incomingTier, incomingPub) {
		incomingLabel = incomingPub
	}
	switch priorKind {
	case "certified":
		if incomingLabel != "" {
			return fmt.Sprintf("Earlier permissions belonged to publisher %s and were not given to this package from %s. Choose below what to allow.", priorPublisher, incomingLabel)
		}
		return fmt.Sprintf("Earlier permissions belonged to publisher %s and were not given to this unsigned package. Choose below what to allow.", priorPublisher)
	case "unsigned":
		return "Earlier permissions belonged to a different unsigned package and were not given to this one. Choose below what to allow."
	default:
		return "Earlier permissions had no proven publisher and were not given to this package. Choose below what to allow."
	}
}

func priorGrantOrigin(rec *store.PluginOwnerRecord) (kind, publisher string) {
	if rec == nil {
		return "unattributed", ""
	}
	if rec.GrantOwner != nil {
		if rec.GrantOwner.PlatformRelease {
			return "certified", platformDisplayPublisher
		}
		if rec.GrantOwner.PublisherID != "" {
			return "certified", rec.GrantOwner.PublisherID
		}
		if rec.GrantOwner.PackageHash != "" {
			return "unsigned", ""
		}
	}
	if !rec.Unowned {
		if rec.DataPlatform {
			return "certified", platformDisplayPublisher
		}
		if rec.DataPublisher != "" {
			return "certified", rec.DataPublisher
		}
		if rec.DataPackageHash != "" {
			return "unsigned", ""
		}
	}
	return "unattributed", ""
}

func (a *App) loadOwnersBookLocked() (*store.PluginOwnersBook, error) {
	if a.store == nil {
		if a.memOwners == nil {
			a.memOwners = &store.PluginOwnersBook{Initialized: true}
		}
		return cloneOwnersBook(a.memOwners), nil
	}
	book, err := a.store.PluginOwners()
	if err != nil {
		return nil, err
	}
	if book == nil {
		book = &store.PluginOwnersBook{}
	}
	return book, nil
}

func (a *App) saveOwnersBookLocked(book *store.PluginOwnersBook) error {

	cp := cloneOwnersBook(book)
	if a.testSaveOwnersBook != nil {
		if err := a.testSaveOwnersBook(cloneOwnersBook(cp)); err != nil {
			return err
		}
	}
	if a.store == nil {
		a.memOwners = cp
		return nil
	}
	return a.store.SetPluginOwners(cp)
}

func cloneOwnersBook(in *store.PluginOwnersBook) *store.PluginOwnersBook {
	if in == nil {
		return &store.PluginOwnersBook{}
	}
	out := &store.PluginOwnersBook{Initialized: in.Initialized}
	if len(in.UpgradeSlots) > 0 {
		out.UpgradeSlots = make(map[string]string, len(in.UpgradeSlots))
		for k, v := range in.UpgradeSlots {
			out.UpgradeSlots[k] = v
		}
	}
	if len(in.UpgradePlatform) > 0 {
		out.UpgradePlatform = make(map[string]bool, len(in.UpgradePlatform))
		for k, v := range in.UpgradePlatform {
			out.UpgradePlatform[k] = v
		}
	}
	if len(in.UpgradeT0Hashes) > 0 {
		out.UpgradeT0Hashes = make(map[string]string, len(in.UpgradeT0Hashes))
		for k, v := range in.UpgradeT0Hashes {
			out.UpgradeT0Hashes[k] = v
		}
	}
	if len(in.Plugins) > 0 {
		out.Plugins = make(map[string]*store.PluginOwnerRecord, len(in.Plugins))
		for id, rec := range in.Plugins {
			if rec == nil {
				continue
			}
			cp := &store.PluginOwnerRecord{
				DataPublisher:   rec.DataPublisher,
				DataPlatform:    rec.DataPlatform,
				DataPackageHash: rec.DataPackageHash,
				Unowned:         rec.Unowned,
			}
			if rec.GrantOwner != nil {
				goCopy := *rec.GrantOwner
				cp.GrantOwner = &goCopy
			}
			if rec.GrantsWithheld != nil {
				whCopy := *rec.GrantsWithheld
				cp.GrantsWithheld = &whCopy
			}
			if len(rec.Standing) > 0 {
				cp.Standing = make(map[string]store.StandingOwner, len(rec.Standing))
				for op, so := range rec.Standing {
					cp.Standing[op] = so
				}
			}
			for _, sa := range rec.SetAside {
				cp.SetAside = append(cp.SetAside, cloneSetAside(sa))
			}
			if rec.PendingSetAside != nil {
				p := cloneSetAside(*rec.PendingSetAside)
				cp.PendingSetAside = &p
			}
			if len(rec.PendingKeyMarkers) > 0 {
				cp.PendingKeyMarkers = append([]string(nil), rec.PendingKeyMarkers...)
			}
			out.Plugins[id] = cp
		}
	}
	return out
}

func cloneSetAside(sa store.PluginSetAside) store.PluginSetAside {
	out := sa
	out.Settings = cloneSettingsMap(sa.Settings)
	return out
}

func cloneSettingsMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func ownerRecordEmpty(rec *store.PluginOwnerRecord) bool {
	return rec == nil || (rec.DataPublisher == "" && !rec.DataPlatform && rec.DataPackageHash == "" && !rec.Unowned &&
		rec.GrantOwner == nil && rec.GrantsWithheld == nil &&
		len(rec.Standing) == 0 && len(rec.SetAside) == 0 && rec.PendingSetAside == nil &&
		len(rec.PendingKeyMarkers) == 0)
}

func (a *App) grantsWithOwners(cfg Config) map[string]broker.Grant {
	if len(cfg.Plugins.Grants) == 0 {
		return nil
	}
	a.ownersMu.Lock()
	book, err := a.loadOwnersBookLocked()
	a.ownersMu.Unlock()
	if err != nil || book == nil {
		return nil
	}
	out := make(map[string]broker.Grant, len(cfg.Plugins.Grants))
	for id, g := range cfg.Plugins.Grants {
		if g.IsAllEmpty() {
			continue
		}
		rec := book.Plugins[id]
		if rec == nil || rec.GrantOwner == nil {
			continue
		}
		digest := g.Digest()
		if digest == "" || rec.GrantOwner.GrantDigest != digest {
			continue
		}
		if rec.GrantOwner.PublisherID == "" && !rec.GrantOwner.PlatformRelease && rec.GrantOwner.PackageHash == "" {
			continue
		}
		g.PublisherID = rec.GrantOwner.PublisherID
		g.PlatformRelease = rec.GrantOwner.PlatformRelease
		g.PackageHash = rec.GrantOwner.PackageHash
		out[id] = g
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *App) effectiveGrant(c Config, ap *pluginhost.ActivePlugin) (broker.Grant, bool) {
	if ap == nil {
		return broker.Grant{}, false
	}
	g, ok := c.Plugins.Grants[ap.ID]
	if !ok || g.IsAllEmpty() {
		return broker.Grant{}, false
	}

	if a.store == nil && pluginSubjectOf(ap) == "" {
		return g, true
	}
	a.ownersMu.Lock()
	book, err := a.loadOwnersBookLocked()
	a.ownersMu.Unlock()
	if err != nil || book == nil {
		return broker.Grant{}, false
	}
	rec := book.Plugins[ap.ID]
	if rec == nil || !grantOwnerMatches(rec.GrantOwner, g, ap.Tier, ap.PublisherID, ap.PackageHash) {
		return broker.Grant{}, false
	}
	g.PublisherID = rec.GrantOwner.PublisherID
	g.PlatformRelease = rec.GrantOwner.PlatformRelease
	g.PackageHash = rec.GrantOwner.PackageHash
	return g, true
}

func (a *App) pluginGrantState(c Config, ap *pluginhost.ActivePlugin) dashboard.PluginGrantsView {
	if ap == nil {
		return dashboard.PluginGrantsView{}
	}
	if g, ok := a.effectiveGrant(c, ap); ok {
		return pluginGrantView(g)
	}
	a.ownersMu.Lock()
	book, err := a.loadOwnersBookLocked()
	a.ownersMu.Unlock()
	var rec *store.PluginOwnerRecord
	if err == nil && book != nil {
		rec = book.Plugins[ap.ID]
	}
	if rec != nil && rec.GrantsWithheld != nil && rec.GrantsWithheld.Reason != "" {
		return dashboard.PluginGrantsView{WithheldReason: rec.GrantsWithheld.Reason}
	}
	if raw, ok := c.Plugins.Grants[ap.ID]; ok && !raw.IsAllEmpty() {
		kind, priorPub := priorGrantOrigin(rec)
		if rec != nil && grantOwnerSubjectMatches(rec.GrantOwner, ap.Tier, ap.PublisherID, ap.PackageHash) {

			kind, priorPub = "unattributed", ""
		}
		return dashboard.PluginGrantsView{
			WithheldReason: grantWithheldSentence(kind, priorPub, ap.Tier, ap.PublisherID),
		}
	}
	return dashboard.PluginGrantsView{}
}

func (a *App) reconcileReloadedPolicy() {
	a.reconcileReloadedGrantOwners()
	a.replacePolicy()
}

func (a *App) grantBoundToTarget(id string, g broker.Grant, target pluginSubjectTarget) bool {
	if g.IsAllEmpty() || target.Subject == "" {
		return false
	}
	a.ownersMu.Lock()
	book, err := a.loadOwnersBookLocked()
	a.ownersMu.Unlock()
	if err != nil || book == nil {
		return false
	}
	rec := book.Plugins[id]
	return rec != nil && grantOwnerMatches(rec.GrantOwner, g, target.Tier, target.PublisherID, target.PackageHash)
}

func (a *App) reconcileReloadedGrantOwners() {
	a.pluginMu.Lock()
	active := append([]*pluginhost.ActivePlugin(nil), a.plugins...)
	a.pluginMu.Unlock()
	if len(active) == 0 {
		return
	}
	a.ownersMu.Lock()
	defer a.ownersMu.Unlock()
	a.cfgMu.RLock()
	if a.cfg == nil {
		a.cfgMu.RUnlock()
		return
	}
	current := *a.cfg
	a.cfgMu.RUnlock()
	book, err := a.loadOwnersBookLocked()
	if err != nil || book == nil {
		return
	}
	dirty := false
	for _, ap := range active {
		if pluginSubjectOf(ap) == "" {
			continue
		}
		g, exists := current.Plugins.Grants[ap.ID]
		rec := book.Plugins[ap.ID]
		if !exists || g.IsAllEmpty() {
			if rec != nil && rec.GrantOwner != nil {
				rec.GrantOwner = nil
				if ownerRecordEmpty(rec) {
					delete(book.Plugins, ap.ID)
				}
				dirty = true
			}
			continue
		}
		if rec != nil && grantOwnerMatches(rec.GrantOwner, g, ap.Tier, ap.PublisherID, ap.PackageHash) {
			continue
		}
		if book.Plugins == nil {
			book.Plugins = map[string]*store.PluginOwnerRecord{}
		}
		if rec == nil {
			rec = &store.PluginOwnerRecord{}
			book.Plugins[ap.ID] = rec
		}
		kind, priorPub := priorGrantOrigin(rec)
		if grantOwnerSubjectMatches(rec.GrantOwner, ap.Tier, ap.PublisherID, ap.PackageHash) {
			kind, priorPub = "unattributed", ""
		}
		rec.GrantOwner = nil
		rec.GrantsWithheld = &store.PluginGrantsWithheld{
			PriorPublisher: priorPub,
			Reason:         grantWithheldSentence(kind, priorPub, ap.Tier, ap.PublisherID),
		}
		dirty = true
	}
	if dirty {
		if err := a.saveOwnersBookLocked(book); err != nil {
			logsink.Warn("plugins.error", "record withheld grant ownership on reload: %v", err)
		}
	}
}

func (a *App) pluginStorageDirs() (dataDir, modelsDir string) {
	if opts := a.pluginOptions(); opts != nil && (opts.PluginDataDir != "" || opts.AdoptModelsDir != "") {
		return opts.PluginDataDir, opts.AdoptModelsDir
	}
	a.cfgMu.RLock()
	hasCfg := a.cfg != nil
	ledger := ""
	if hasCfg {
		ledger = a.cfg.Identity.LedgerPath
	}
	a.cfgMu.RUnlock()
	if ledger == "" {
		return "", ""
	}
	base := identityDataDir(ledger)
	return filepath.Join(base, "plugins-data"), filepath.Join(base, "plugins-models")
}

func (a *App) initPluginOwnersBoundary() error {
	if a.store == nil {
		return nil
	}
	a.ownersMu.Lock()
	book, err := a.loadOwnersBookLocked()
	a.ownersMu.Unlock()
	if err != nil {
		return err
	}
	if book.Initialized {
		return nil
	}
	disc := a.discoverPlugins()
	if disc.Err != nil {
		return fmt.Errorf("scan plugins for upgrade boundary: %w", disc.Err)
	}
	opts := a.pluginOptions()
	slots := map[string]string{}
	platformSlots := map[string]bool{}
	t0Hashes := map[string]string{}
	ambiguous := map[string]bool{}
	markAmbiguous := func(id string) {
		ambiguous[id] = true
		delete(slots, id)
		delete(platformSlots, id)
		delete(t0Hashes, id)
	}
	for _, f := range disc.Found {
		if f.Err != nil || f.Package == "" {
			continue
		}
		res, verr := pluginhost.Verify(f.Package, opts)
		if verr != nil || res == nil || res.Manifest == nil {
			continue
		}
		id := res.Manifest.ID
		if ambiguous[id] {
			continue
		}
		if isPlatformRelease(res.Tier, res.PublisherID) {
			if _, existsCert := slots[id]; existsCert {
				markAmbiguous(id)
				continue
			}
			if _, existsT0 := t0Hashes[id]; existsT0 {
				markAmbiguous(id)
				continue
			}
			platformSlots[id] = true
		} else if isCertifiedPublisher(res.Tier, res.PublisherID) {
			if prev, exists := slots[id]; exists && prev != res.PublisherID {
				markAmbiguous(id)
				continue
			}
			if platformSlots[id] {
				markAmbiguous(id)
				continue
			}
			if _, existsT0 := t0Hashes[id]; existsT0 {
				markAmbiguous(id)
				continue
			}
			slots[id] = res.PublisherID
		} else if !res.Tier.PublisherProven() && res.PackageHash != "" {
			if _, existsCert := slots[id]; existsCert || platformSlots[id] {
				markAmbiguous(id)
				continue
			}
			if prev, exists := t0Hashes[id]; exists && prev != res.PackageHash {
				markAmbiguous(id)
				continue
			}
			t0Hashes[id] = res.PackageHash
		}
	}

	a.ownersMu.Lock()
	defer a.ownersMu.Unlock()
	book, err = a.loadOwnersBookLocked()
	if err != nil {
		return err
	}
	if book.Initialized {
		return nil
	}
	book.Initialized = true
	if len(slots) > 0 {
		book.UpgradeSlots = slots
	}
	if len(platformSlots) > 0 {
		book.UpgradePlatform = platformSlots
	}
	if len(t0Hashes) > 0 {
		book.UpgradeT0Hashes = t0Hashes
	}
	if err := a.saveOwnersBookLocked(book); err != nil {
		if errors.As(err, new(*store.FrozenError)) {
			return nil
		}
		return err
	}
	return nil
}

func publisherLabel(tier packagefmt.Tier, pub string) string {
	if isPlatformRelease(tier, pub) {
		return platformDisplayPublisher + " (" + tier.String() + ")"
	}
	if isCertifiedPublisher(tier, pub) {
		return pub + " (" + tier.String() + ")"
	}
	return "uncertified (" + tier.String() + ")"
}

func priorPublisherLabel(pub string) string {
	if pub == "" {
		return "unrecorded publisher"
	}
	return pub
}

type legacyInventory struct {
	hasInventory      bool
	verifiedInstalled []string
	diskClaimants     []string
}

func (a *App) collectLegacyInventory(ctx context.Context, ids ...string) (legacyInventory, error) {
	dataBase, modelsBase := a.pluginStorageDirs()
	needed := false
	for _, id := range ids {
		if id == "" || strings.Contains(id, "@") {
			continue
		}
		for _, base := range []string{dataBase, modelsBase} {
			if base == "" {
				continue
			}
			has, err := pluginhost.HasRealLegacyDir(base, id)
			if err != nil {
				return legacyInventory{}, err
			}
			if has {
				needed = true
				break
			}
		}
		if needed {
			break
		}
	}
	if !needed {
		return legacyInventory{}, nil
	}
	var inv legacyInventory
	opts := a.pluginOptions()
	if opts != nil && opts.LegacyStorageOwners != nil {
		installed, err := opts.LegacyStorageOwners(ctx)
		if err != nil {
			return legacyInventory{}, err
		}
		inv.hasInventory = true
		inv.verifiedInstalled = installed
	}
	if disc := a.discoverPlugins(); disc.Err == nil {
		for _, f := range disc.Found {
			if f.Err != nil || f.Package == "" {
				continue
			}
			if res, verr := pluginhost.Verify(f.Package, opts); verr == nil && res != nil && res.Manifest != nil && res.Manifest.ID != "" {
				inv.diskClaimants = append(inv.diskClaimants, res.Manifest.ID)
			}
		}
	}
	return inv, nil
}

func (a *App) stateClaimantIDs(book *store.PluginOwnersBook) []string {
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !strings.Contains(id, "@") {
			seen[id] = true
		}
	}
	if book != nil {
		for id := range book.Plugins {
			add(id)
		}
		for id := range book.UpgradeSlots {
			add(id)
		}
		for id := range book.UpgradePlatform {
			add(id)
		}
		for id := range book.UpgradeT0Hashes {
			add(id)
		}
	}
	if a.hasConfig() {
		cfg := a.configSnapshot()
		for id := range cfg.Plugins.Settings {
			add(id)
		}
		for id := range cfg.Plugins.Grants {
			add(id)
		}
	}
	if a.store != nil {
		if ids, err := a.store.PluginReceiptIDs(); err == nil {
			for _, id := range ids {
				add(id)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (a *App) resolveLegacyOwnership(base, id string, inv legacyInventory, stateClaimants []string) (pluginhost.LegacyDirStatus, error) {
	if base == "" {
		return pluginhost.LegacyDirAbsent, nil
	}
	extra := make([]string, 0, len(inv.diskClaimants)+len(stateClaimants))
	extra = append(extra, inv.diskClaimants...)
	extra = append(extra, stateClaimants...)
	return pluginhost.ResolveLegacyDirOwner(base, id, inv.hasInventory, inv.verifiedInstalled, extra)
}

func (a *App) startPluginSubsystem(toolReg *tools.Registry, pluginOpts *pluginhost.Options) {
	a.pluginToolReg = toolReg
	a.pluginOpts = pluginOpts
	if err := a.initPluginOwnersBoundary(); err != nil {
		logsink.Warn("plugins.error", "upgrade-boundary plugin ownership scan failed: %v", err)
	}
	a.rescanPlugins(a.bgCtx)
}

func (a *App) configurePluginStorage(opts *pluginhost.Options, cfg Config) {
	dataDir := identityDataDir(cfg.Identity.LedgerPath)
	opts.PluginDataDir = filepath.Join(dataDir, "plugins-data")
	opts.PreparePublisherStorage = a.reconcilePluginPublisher
	opts.StoreDir = a.pluginStoreDir(cfg)
	opts.AdoptModelsDir = filepath.Join(dataDir, "plugins-models")
	opts.AdoptRuntimeDir = filepath.Join(dataDir, "plugins-runtime")
}

func (a *App) reconcileServingPluginPublisher(ctx context.Context, serving *pluginhost.ActivePlugin, id string, tier packagefmt.Tier, publisherID, packageHash string) error {
	servingPlat := isPlatformRelease(serving.Tier, serving.PublisherID)
	incomingPlat := isPlatformRelease(tier, publisherID)
	if serving.Tier.PublisherProven() != tier.PublisherProven() ||
		servingPlat != incomingPlat ||
		(isCertifiedPublisher(tier, publisherID) && serving.PublisherID != publisherID) {
		return fmt.Errorf("plugin %s: refusing side-by-side publisher change (%s -> %s) while %s serves; uninstall first",
			id, publisherLabel(serving.Tier, serving.PublisherID), publisherLabel(tier, publisherID), serving.Version)
	}
	if !tier.PublisherProven() && serving.PackageHash != packageHash {
		inv, err := a.collectLegacyInventory(ctx, id)
		if err != nil {
			return fmt.Errorf("plugin %s: legacy storage inventory: %w", id, err)
		}
		var credDir string
		if a.hasConfig() {
			d, derr := a.credentialsDir()
			if derr != nil && !errors.Is(derr, errNoIdentityDir) {
				return fmt.Errorf("plugin %s: credentials directory: %w", id, derr)
			}
			credDir = d
		}
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		book, err := a.loadOwnersBookLocked()
		if err != nil {
			return err
		}
		dataBase, modelsBase := a.pluginStorageDirs()
		stateClaimants := a.stateClaimantIDs(book)
		dataLegacyStatus, lerr := a.resolveLegacyOwnership(dataBase, id, inv, stateClaimants)
		if lerr != nil {
			return fmt.Errorf("plugin %s: %w", id, lerr)
		}
		modelsLegacyStatus, lerr := a.resolveLegacyOwnership(modelsBase, id, inv, stateClaimants)
		if lerr != nil {
			return fmt.Errorf("plugin %s: %w", id, lerr)
		}
		hasData, herr := a.pluginHasRetainedData(id, credDir, serving, dataLegacyStatus == pluginhost.LegacyDirOwned, modelsLegacyStatus == pluginhost.LegacyDirOwned)
		if herr != nil {
			return herr
		}
		hasPerms, perr := a.pluginHasRetainedPermissions(id, credDir, book.Plugins[id])
		if perr != nil {
			return perr
		}
		if hasData || hasPerms {
			return fmt.Errorf("plugin %s: refusing side-by-side unsigned build change while %s serves with retained data or permissions; restart or uninstall to set aside prior state",
				id, serving.Version)
		}
		if book.Plugins == nil {
			book.Plugins = map[string]*store.PluginOwnerRecord{}
		}
		rec := book.Plugins[id]
		if rec != nil && len(rec.PendingKeyMarkers) > 0 {
			if merr := a.retryPendingKeyMarkersInBookLocked(book, id, credDir); merr != nil {
				return fmt.Errorf("plugin %s: finish prior key marker cleanup: %w", id, merr)
			}
			rec = book.Plugins[id]
		}
		if rec == nil {
			rec = &store.PluginOwnerRecord{}
		}
		rec.DataPlatform = false
		rec.DataPublisher = ""
		rec.DataPackageHash = packageHash
		rec.Unowned = false
		rec.GrantOwner = nil
		rec.GrantsWithheld = nil
		book.Plugins[id] = rec
		clearUpgradeEligibility(book, id)
		return a.saveOwnersBookLocked(book)
	}
	return nil
}

func (a *App) reconcileSameOwnerGrantsLocked(book *store.PluginOwnersBook, id string, rec *store.PluginOwnerRecord, tier packagefmt.Tier, publisherID, packageHash string) (bool, error) {
	dirty := clearUpgradeEligibility(book, id)
	policyChanged := false
	if tier.PublisherProven() && rec.DataPackageHash != "" {
		rec.DataPackageHash = ""
		dirty = true
	}
	var g broker.Grant
	hasGrant := false
	if a.hasConfig() {
		g, hasGrant = a.configSnapshot().Plugins.Grants[id]
		hasGrant = hasGrant && !g.IsAllEmpty()
	}
	if hasGrant {
		if grantOwnerMatches(rec.GrantOwner, g, tier, publisherID, packageHash) {
			if rec.GrantsWithheld != nil {
				rec.GrantsWithheld = nil
				dirty = true
				policyChanged = true
			}
		} else {

			kind, priorPub := priorGrantOrigin(rec)
			if rec.GrantOwner == nil || grantOwnerSubjectMatches(rec.GrantOwner, tier, publisherID, packageHash) {
				kind, priorPub = "unattributed", ""
			}
			rec.GrantOwner = nil
			rec.GrantsWithheld = &store.PluginGrantsWithheld{
				PriorPublisher: priorPub,
				Reason:         grantWithheldSentence(kind, priorPub, tier, publisherID),
			}
			dirty = true
			policyChanged = true
		}
	} else if rec.GrantOwner != nil {
		rec.GrantOwner = nil
		dirty = true
		policyChanged = true
	}
	if dirty {
		book.Plugins[id] = rec
		if err := a.saveOwnersBookLocked(book); err != nil {
			return false, err
		}
	}
	return policyChanged, nil
}

func (a *App) withholdPriorPermissionsLocked(book *store.PluginOwnersBook, id, credDir string, rec *store.PluginOwnerRecord, tier packagefmt.Tier, publisherID, packageHash string, priorKind, priorPub string) (bool, error) {
	publishedCfg, err := a.clearPriorPermissionsNoBroadcast(book, id, credDir)
	if err != nil {
		return publishedCfg, fmt.Errorf("plugin %s: withhold prior permissions: %w", id, err)
	}
	if cur := book.Plugins[id]; cur != nil && cur != rec {
		rec.PendingKeyMarkers = cur.PendingKeyMarkers
	}
	rec.GrantOwner = nil
	rec.Standing = nil
	rec.GrantsWithheld = &store.PluginGrantsWithheld{
		PriorPublisher: priorPub,
		Reason:         grantWithheldSentence(priorKind, priorPub, tier, publisherID),
	}
	rec.Unowned = false
	setRecordDataOwner(rec, tier, publisherID, packageHash)
	book.Plugins[id] = rec
	if err := a.saveOwnersBookLocked(book); err != nil {
		return publishedCfg, err
	}
	logsink.Warn("plugins.decision", "plugin %s: %s", id, rec.GrantsWithheld.Reason)
	return publishedCfg, nil
}

func (a *App) reconcileUnattributedPublisherLocked(book *store.PluginOwnersBook, id, credDir string, rec *store.PluginOwnerRecord, tier packagefmt.Tier, publisherID, packageHash string, hasData, hasPerms, dataLegacyOwned, modelsLegacyOwned bool) (changed bool, publishedCfg bool, err error) {
	target := pluginSubjectTarget{
		Tier:        tier,
		PublisherID: publisherID,
		PackageHash: packageHash,
		Subject:     pluginSubject(tier, publisherID, packageHash),
	}
	adoptGrant := func() {
		if !a.hasConfig() {
			return
		}
		if g, ok := a.configSnapshot().Plugins.Grants[id]; ok && !g.IsAllEmpty() {
			rec.GrantOwner = grantOwnerFor(target, g)
		}
		rec.GrantsWithheld = nil
	}
	if !hasData && !hasPerms {
		setRecordDataOwner(rec, tier, publisherID, packageHash)
		rec.Unowned = false
		if !ownerRecordEmpty(rec) {
			book.Plugins[id] = rec
		}
		clearUpgradeEligibility(book, id)
		return false, false, a.saveOwnersBookLocked(book)
	}
	eligible := false
	if isPlatformRelease(tier, publisherID) {
		eligible = book.UpgradePlatform[id]
	} else if isCertifiedPublisher(tier, publisherID) {
		eligiblePub, ok := book.UpgradeSlots[id]
		eligible = ok && eligiblePub != "" && eligiblePub == publisherID
	} else {
		expectedHash, ok := book.UpgradeT0Hashes[id]
		eligible = ok && expectedHash != "" && expectedHash == packageHash
	}
	clearUpgradeEligibility(book, id)
	if eligible {
		hadWithheld := rec.GrantsWithheld != nil
		setRecordDataOwner(rec, tier, publisherID, packageHash)
		rec.Unowned = false
		adoptGrant()
		book.Plugins[id] = rec
		if err := a.saveOwnersBookLocked(book); err != nil {
			return false, false, err
		}
		logsink.Info("plugins.decision", "plugin %s: adopted pre-upgrade stored data and permissions for %s (upgrade-boundary policy)", id, publisherLabel(tier, publisherID))
		return rec.GrantOwner != nil || hadWithheld, false, nil
	}
	if hasData {
		publishedCfg, err = a.finishSetAsideLocked(book, id, credDir, rec, tier, publisherID, packageHash, hasPerms, "unattributed", "", dataLegacyOwned, modelsLegacyOwned)
		return true, publishedCfg, err
	}
	publishedCfg, err = a.withholdPriorPermissionsLocked(book, id, credDir, rec, tier, publisherID, packageHash, "unattributed", "")
	return true, publishedCfg, err
}

func (a *App) reconcilePluginPublisher(ctx context.Context, id string, tier packagefmt.Tier, publisherID, packageHash string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if serving := a.activePlugin(id); serving != nil {
		return a.reconcileServingPluginPublisher(ctx, serving, id, tier, publisherID, packageHash)
	}
	if err := a.initPluginOwnersBoundary(); err != nil {
		return fmt.Errorf("plugin %s: upgrade boundary: %w", id, err)
	}
	inv, err := a.collectLegacyInventory(ctx, id)
	if err != nil {
		return fmt.Errorf("plugin %s: legacy storage inventory: %w", id, err)
	}
	var credDir string
	if a.hasConfig() {
		d, derr := a.credentialsDir()
		if derr != nil && !errors.Is(derr, errNoIdentityDir) {
			return fmt.Errorf("plugin %s: credentials directory: %w", id, derr)
		}
		credDir = d
	}

	changed := false
	publishedCfg := false
	err = func() error {
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		book, err := a.loadOwnersBookLocked()
		if err != nil {
			return err
		}
		if a.store != nil && !book.Initialized {
			return fmt.Errorf("plugin %s: cannot establish publisher ownership boundary while store is read-only", id)
		}
		if book.Plugins == nil {
			book.Plugins = map[string]*store.PluginOwnerRecord{}
		}
		rec := book.Plugins[id]
		if rec != nil && len(rec.PendingKeyMarkers) > 0 {
			if merr := a.retryPendingKeyMarkersInBookLocked(book, id, credDir); merr != nil {
				return fmt.Errorf("plugin %s: finish prior key marker cleanup: %w", id, merr)
			}
			rec = book.Plugins[id]
		}
		if rec == nil {
			rec = &store.PluginOwnerRecord{}
		}

		dataBase, modelsBase := a.pluginStorageDirs()
		stateClaimants := a.stateClaimantIDs(book)
		dataLegacyStatus, lerr := a.resolveLegacyOwnership(dataBase, id, inv, stateClaimants)
		if lerr != nil {
			return fmt.Errorf("plugin %s: %w", id, lerr)
		}
		modelsLegacyStatus, lerr := a.resolveLegacyOwnership(modelsBase, id, inv, stateClaimants)
		if lerr != nil {
			return fmt.Errorf("plugin %s: %w", id, lerr)
		}
		dataLegacyOwned := dataLegacyStatus == pluginhost.LegacyDirOwned
		modelsLegacyOwned := modelsLegacyStatus == pluginhost.LegacyDirOwned

		incomingSubject := pluginSubject(tier, publisherID, packageHash)

		if rec.PendingSetAside != nil {
			changed = true
			hasPerms, perr := a.pluginHasRetainedPermissions(id, credDir, rec)
			if perr != nil {
				return perr
			}
			priorKind, priorPub := priorGrantOrigin(rec)
			if priorPub == "" {
				if rec.PendingSetAside.PlatformRelease {
					priorKind, priorPub = "certified", platformDisplayPublisher
				} else if rec.PendingSetAside.PublisherID != "" {
					priorKind, priorPub = "certified", rec.PendingSetAside.PublisherID
				}
			}
			var ferr error
			publishedCfg, ferr = a.finishSetAsideLocked(book, id, credDir, rec, tier, publisherID, packageHash, hasPerms, priorKind, priorPub, dataLegacyOwned, modelsLegacyOwned)
			return ferr
		}

		if incomingSubject != "" && recordSubject(rec) == incomingSubject {
			var serr error
			changed, serr = a.reconcileSameOwnerGrantsLocked(book, id, rec, tier, publisherID, packageHash)
			return serr
		}

		hasData, err := a.pluginHasRetainedData(id, credDir, nil, dataLegacyOwned, modelsLegacyOwned)
		if err != nil {
			return err
		}
		hasPerms, err := a.pluginHasRetainedPermissions(id, credDir, rec)
		if err != nil {
			return err
		}

		if rec.DataPublisher == "" && !rec.DataPlatform && rec.DataPackageHash == "" && !rec.Unowned {
			var uerr error
			changed, publishedCfg, uerr = a.reconcileUnattributedPublisherLocked(book, id, credDir, rec, tier, publisherID, packageHash, hasData, hasPerms, dataLegacyOwned, modelsLegacyOwned)
			return uerr
		}

		clearUpgradeEligibility(book, id)
		priorKind, priorPub := priorGrantOrigin(rec)
		if !hasData && !hasPerms {
			if rec.GrantsWithheld != nil {
				changed = true
			}
			rec.Unowned = false
			rec.GrantOwner = nil
			rec.GrantsWithheld = nil
			setRecordDataOwner(rec, tier, publisherID, packageHash)
			if ownerRecordEmpty(rec) {
				delete(book.Plugins, id)
			} else {
				book.Plugins[id] = rec
			}
			return a.saveOwnersBookLocked(book)
		}
		changed = true
		if hasData {
			var ferr error
			publishedCfg, ferr = a.finishSetAsideLocked(book, id, credDir, rec, tier, publisherID, packageHash, hasPerms, priorKind, priorPub, dataLegacyOwned, modelsLegacyOwned)
			return ferr
		}
		var werr error
		publishedCfg, werr = a.withholdPriorPermissionsLocked(book, id, credDir, rec, tier, publisherID, packageHash, priorKind, priorPub)
		return werr
	}()
	if publishedCfg {
		a.profileChanged()
	} else if changed && err == nil {
		a.replacePolicy()
		a.pluginsChanged()
	}
	if err == nil {
		a.invalidateConnectAsks(id, pluginSubject(tier, publisherID, packageHash))
	}
	return err
}

func setAsideReason(rec *store.PluginOwnerRecord, incomingTier packagefmt.Tier, incomingPub string) string {
	incomingLabel := ""
	if isPlatformRelease(incomingTier, incomingPub) {
		incomingLabel = platformDisplayPublisher
	} else if isCertifiedPublisher(incomingTier, incomingPub) {
		incomingLabel = incomingPub
	}
	priorPub := ""
	if rec != nil {
		if rec.DataPlatform {
			priorPub = platformDisplayPublisher
		} else if rec.DataPublisher != "" {
			priorPub = rec.DataPublisher
		}
	}
	if priorPub != "" {
		if incomingLabel != "" {
			return fmt.Sprintf("publisher changed (%s -> %s)", priorPub, incomingLabel)
		}
		return fmt.Sprintf("unsigned package replaced certified publisher %s", priorPub)
	}
	if rec != nil && rec.DataPackageHash != "" {
		if incomingLabel != "" {
			return fmt.Sprintf("certified publisher %s replaced unsigned package", incomingLabel)
		}
		return "unsigned package changed (different build hash; unsigned packages prove no publisher)"
	}
	if incomingLabel != "" {
		return fmt.Sprintf("prior data had no proven publisher for certified publisher %s", incomingLabel)
	}
	return "unsigned package proves no publisher for prior data"
}

func (a *App) finishSetAsideLocked(book *store.PluginOwnersBook, id, credDir string, rec *store.PluginOwnerRecord, incomingTier packagefmt.Tier, incomingPub, incomingHash string, hasPerms bool, priorKind, priorPub string, dataLegacyOwned, modelsLegacyOwned bool) (bool, error) {

	if rec.PendingSetAside == nil {
		bucketID, err := newSetAsideBucketID(id)
		if err != nil {
			return false, err
		}
		var oldSettings map[string]any
		if a.hasConfig() {
			var serr error
			oldSettings, serr = retainedSettingsExcludingOwnedKeys(a.configSnapshot(), credDir, nil, id)
			if serr != nil {
				return false, fmt.Errorf("plugin %s: inspect retained settings: %w", id, serr)
			}
		}
		rec.PendingSetAside = &store.PluginSetAside{
			BucketID:        bucketID,
			PublisherID:     rec.DataPublisher,
			PlatformRelease: rec.DataPlatform,
			Reason:          setAsideReason(rec, incomingTier, incomingPub),
			SetAsideAt:      time.Now().UTC().Format(time.RFC3339),
			Settings:        oldSettings,
		}
		book.Plugins[id] = rec
		clearUpgradeEligibility(book, id)
		if err := a.saveOwnersBookLocked(book); err != nil {
			return false, fmt.Errorf("plugin %s: record set-aside intent: %w", id, err)
		}
	}
	pending := *rec.PendingSetAside
	dataBase, modelsBase := a.pluginStorageDirs()

	if err := moveStorageDirToSetAside(dataBase, id, pending.BucketID, dataLegacyOwned); err != nil {
		return false, fmt.Errorf("plugin %s: set aside private files: %w", id, err)
	}
	if a.testAfterSetAsideDataMove != nil {
		if err := a.testAfterSetAsideDataMove(id, pending.BucketID); err != nil {
			return false, err
		}
	}

	if err := moveStorageDirToSetAside(modelsBase, id, pending.BucketID, modelsLegacyOwned); err != nil {
		return false, fmt.Errorf("plugin %s: set aside legacy models: %w", id, err)
	}

	if a.testBeforeSetAsideFinalize != nil {
		if err := a.testBeforeSetAsideFinalize(id, pending.BucketID); err != nil {
			return false, err
		}
	}
	publishedCfg := false
	if hasPerms {
		pubPerms, err := a.clearPriorPermissionsNoBroadcast(book, id, credDir)
		publishedCfg = publishedCfg || pubPerms
		if err != nil {
			return publishedCfg, fmt.Errorf("plugin %s: withhold prior permissions: %w", id, err)
		}
	}
	pubSettings, err := a.clearAllPluginSettingsNoBroadcast(id)
	publishedCfg = publishedCfg || pubSettings
	if err != nil {
		return publishedCfg, fmt.Errorf("plugin %s: clear prior publisher settings: %w", id, err)
	}

	alreadyListed := false
	for _, existing := range rec.SetAside {
		if existing.BucketID == pending.BucketID {
			alreadyListed = true
			break
		}
	}
	if !alreadyListed {
		rec.SetAside = append(rec.SetAside, cloneSetAside(pending))
	}
	rec.PendingSetAside = nil
	rec.Unowned = false
	rec.GrantOwner = nil
	rec.Standing = nil
	if hasPerms {
		rec.GrantsWithheld = &store.PluginGrantsWithheld{
			PriorPublisher: priorPub,
			Reason:         grantWithheldSentence(priorKind, priorPub, incomingTier, incomingPub),
		}
	} else {
		rec.GrantsWithheld = nil
	}
	setRecordDataOwner(rec, incomingTier, incomingPub, incomingHash)
	book.Plugins[id] = rec
	if a.store != nil {
		if err := a.store.FinalizeSetAsidePluginStored(id, pending.BucketID, book); err != nil {
			return publishedCfg, fmt.Errorf("plugin %s: finalize set-aside: %w", id, err)
		}
	} else {
		a.memOwners = cloneOwnersBook(book)
	}
	logsink.Warn("plugins.decision", "plugin %s: %s — earlier stored data and settings were set aside (%s) and not handed to the new package; remove them under STORED BY PLUGINS if no longer needed",
		id, pending.Reason, pending.BucketID)
	return publishedCfg, nil
}

func newSetAsideBucketID(id string) (string, error) {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return id + "@setaside-" + hex.EncodeToString(nonce[:]), nil
}

func (a *App) recordUninstallOwner(id string) error {
	if a.store == nil {
		return nil
	}
	if err := a.initPluginOwnersBoundary(); err != nil {
		return err
	}
	var tier packagefmt.Tier
	var pub, pkgHash string
	ap := a.activePlugin(id)
	if ap != nil {
		tier, pub, pkgHash = ap.Tier, ap.PublisherID, ap.PackageHash
	}
	var credDir string
	if a.hasConfig() {
		d, derr := a.credentialsDir()
		if derr != nil && !errors.Is(derr, errNoIdentityDir) {
			return fmt.Errorf("credentials directory: %w", derr)
		}
		credDir = d
	}
	inv, err := a.collectLegacyInventory(a.lifetime(), id)
	if err != nil {
		return fmt.Errorf("legacy storage inventory: %w", err)
	}

	a.ownersMu.Lock()
	defer a.ownersMu.Unlock()
	book, err := a.loadOwnersBookLocked()
	if err != nil {
		return err
	}
	eligiblePub := book.UpgradeSlots[id]
	eligiblePlat := book.UpgradePlatform[id]
	eligibleT0Hash := book.UpgradeT0Hashes[id]
	rec := book.Plugins[id]
	if rec == nil {
		rec = &store.PluginOwnerRecord{}
	}
	var hasData bool
	needAttr := rec.DataPublisher == "" && !rec.DataPlatform && rec.DataPackageHash == "" && !rec.Unowned
	if needAttr {
		dataBase, modelsBase := a.pluginStorageDirs()
		stateClaimants := a.stateClaimantIDs(book)
		dataLegacyStatus, lerr := a.resolveLegacyOwnership(dataBase, id, inv, stateClaimants)
		if lerr != nil {
			return fmt.Errorf("legacy data ownership: %w", lerr)
		}
		modelsLegacyStatus, lerr := a.resolveLegacyOwnership(modelsBase, id, inv, stateClaimants)
		if lerr != nil {
			return fmt.Errorf("legacy models ownership: %w", lerr)
		}
		var herr error
		hasData, herr = a.pluginHasRetainedData(id, credDir, ap, dataLegacyStatus == pluginhost.LegacyDirOwned, modelsLegacyStatus == pluginhost.LegacyDirOwned)
		if herr != nil {
			return herr
		}
	}

	dirty := clearUpgradeEligibility(book, id)
	if needAttr {
		if isPlatformRelease(tier, pub) || isCertifiedPublisher(tier, pub) {
			setRecordDataOwner(rec, tier, pub, pkgHash)
			if book.Plugins == nil {
				book.Plugins = map[string]*store.PluginOwnerRecord{}
			}
			book.Plugins[id] = rec
			dirty = true
		} else if !tier.PublisherProven() && pkgHash != "" && hasData {
			rec.DataPackageHash = pkgHash
			if book.Plugins == nil {
				book.Plugins = map[string]*store.PluginOwnerRecord{}
			}
			book.Plugins[id] = rec
			dirty = true
		} else if hasData {
			if eligiblePlat {
				rec.DataPlatform = true
			} else if eligiblePub != "" {
				rec.DataPublisher = eligiblePub
			} else if eligibleT0Hash != "" {
				rec.DataPackageHash = eligibleT0Hash
			} else {
				rec.Unowned = true
			}
			if book.Plugins == nil {
				book.Plugins = map[string]*store.PluginOwnerRecord{}
			}
			book.Plugins[id] = rec
			dirty = true
		}
	}
	if !dirty {
		return nil
	}
	if err := a.saveOwnersBookLocked(book); err != nil {
		if errors.As(err, new(*store.FrozenError)) {
			return nil
		}
		return err
	}
	return nil
}

func (a *App) clearPluginAuthorityOwners(pluginID string) error {
	a.ownersMu.Lock()
	defer a.ownersMu.Unlock()
	return a.clearPluginAuthorityOwnersLocked(pluginID)
}

func (a *App) clearPluginAuthorityOwnersLocked(pluginID string) error {
	book, err := a.loadOwnersBookLocked()
	if err != nil {
		return err
	}
	return a.clearPluginAuthorityOwnersInBookLocked(book, pluginID)
}

func (a *App) clearPluginAuthorityOwnersInBookLocked(book *store.PluginOwnersBook, pluginID string) error {
	if book == nil {
		return nil
	}
	rec := book.Plugins[pluginID]
	if rec == nil || (len(rec.Standing) == 0 && rec.GrantOwner == nil && rec.GrantsWithheld == nil) {
		return nil
	}
	rec.Standing = nil
	rec.GrantOwner = nil
	rec.GrantsWithheld = nil
	if ownerRecordEmpty(rec) {
		delete(book.Plugins, pluginID)
	}
	return a.saveOwnersBookLocked(book)
}

func (a *App) hasStandingOwners(pluginID string) bool {
	a.ownersMu.Lock()
	defer a.ownersMu.Unlock()
	book, err := a.loadOwnersBookLocked()
	if err != nil || book == nil {
		return false
	}
	rec := book.Plugins[pluginID]
	return rec != nil && len(rec.Standing) > 0
}

func (a *App) standingOwnerMatches(pluginID, operation string, sub pluginhost.StandingSubject) bool {
	a.ownersMu.Lock()
	book, err := a.loadOwnersBookLocked()
	a.ownersMu.Unlock()
	if err != nil || book == nil {
		return false
	}
	rec := book.Plugins[pluginID]
	if rec == nil {
		return false
	}
	owner, ok := rec.Standing[operation]
	if !ok {
		return false
	}
	return standingOwnerMatchesSubject(owner, sub.Tier, sub.PublisherID, sub.PackageHash)
}

func (a *App) hasConfig() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg != nil
}

func (a *App) pluginHasRetainedPermissions(id, credDir string, rec *store.PluginOwnerRecord) (bool, error) {
	if rec != nil && (rec.GrantOwner != nil || len(rec.Standing) > 0 || len(rec.PendingKeyMarkers) > 0) {
		return true, nil
	}
	if !a.hasConfig() {
		return false, nil
	}
	cfg := a.configSnapshot()
	if g, ok := cfg.Plugins.Grants[id]; ok && !g.IsAllEmpty() {
		return true, nil
	}
	if credDir != "" && len(cfg.Plugins.AuthProfiles) > 0 {
		owned, inspectErrs, err := ownedPastedKeysForWithDir(cfg, credDir, nil, id)
		if err != nil && !errors.Is(err, errNoIdentityDir) {
			return false, err
		}
		if len(inspectErrs) > 0 {
			return false, fmt.Errorf("pasted key ownership for %s could not be verified: %s", id, strings.Join(inspectErrs, "; "))
		}
		if len(owned) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func retainedSettingsExcludingOwnedKeys(cfg Config, credDir string, ap *pluginhost.ActivePlugin, id string) (map[string]any, error) {
	raw := cfg.Plugins.Settings[id]
	if len(raw) == 0 {
		return nil, nil
	}
	ownedSecretKeys := map[string]bool{}
	if credDir != "" && len(cfg.Plugins.AuthProfiles) > 0 {
		owned, inspectErrs, err := ownedPastedKeysForWithDir(cfg, credDir, ap, id)
		if err != nil && !errors.Is(err, errNoIdentityDir) {
			return nil, err
		}
		if len(inspectErrs) > 0 {
			return nil, fmt.Errorf("pasted key ownership for %s could not be verified: %s", id, strings.Join(inspectErrs, "; "))
		}
		for _, k := range owned {
			for _, sk := range k.keys {
				ownedSecretKeys[sk] = true
			}
		}
	}
	var kept map[string]any
	for k, v := range raw {
		if ownedSecretKeys[k] {
			continue
		}
		if kept == nil {
			kept = make(map[string]any, len(raw))
		}
		kept[k] = v
	}
	return kept, nil
}

func (a *App) pluginHasRetainedData(id, credDir string, ap *pluginhost.ActivePlugin, dataLegacyOwned, modelsLegacyOwned bool) (bool, error) {
	if a.store != nil {
		hasDB, err := a.store.PluginHasPersistentStored(id)
		if err != nil {
			return false, err
		}
		if hasDB {
			return true, nil
		}
	}
	if a.hasConfig() {
		kept, serr := retainedSettingsExcludingOwnedKeys(a.configSnapshot(), credDir, ap, id)
		if serr != nil {
			return false, serr
		}
		if len(kept) > 0 {
			return true, nil
		}
	}
	dataBase, modelsBase := a.pluginStorageDirs()
	bases := []struct {
		dir         string
		legacyOwned bool
	}{
		{dataBase, dataLegacyOwned},
		{modelsBase, modelsLegacyOwned},
	}
	for _, b := range bases {
		if b.dir == "" {
			continue
		}
		if err := pluginhost.CheckManagedStorageRoot(b.dir, ".by-id"); err != nil {
			return false, err
		}
		byID := pluginhost.PluginStorageDir(b.dir, id)
		if linked, err := pluginhost.IsDirLink(byID); err != nil {
			return false, err
		} else if linked {
			return true, nil
		}
		if has, err := dirHasAnyEntry(byID); err != nil {
			return false, err
		} else if has {
			return true, nil
		}
		if b.legacyOwned {
			if has, err := dirHasAnyEntry(pluginhost.PluginLegacyDir(b.dir, id)); err != nil {
				return false, err
			} else if has {
				return true, nil
			}
		}
	}
	return false, nil
}

func dirHasAnyEntry(dir string) (bool, error) {
	if dir == "" {
		return false, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(entries) > 0, nil
}

func moveStorageDirToSetAside(base, id, bucketID string, legacyOwned bool) error {
	if base == "" {
		return nil
	}
	if err := pluginhost.CheckManagedStorageRoot(base, ".by-id"); err != nil {
		return err
	}
	if err := pluginhost.CheckManagedStorageRoot(base, ".setaside"); err != nil {
		return err
	}
	srcByID := pluginhost.PluginStorageDir(base, id)
	srcLegacy := pluginhost.PluginLegacyDir(base, id)
	dest := pluginhost.PluginSetAsideDir(base, bucketID)

	_, byIDErr := os.Lstat(srcByID)
	if byIDErr != nil && !errors.Is(byIDErr, fs.ErrNotExist) {
		return byIDErr
	}
	hasByID := byIDErr == nil
	byIDLinked := false
	if hasByID {
		var lerr error
		byIDLinked, lerr = pluginhost.IsDirLink(srcByID)
		if lerr != nil {
			return lerr
		}
		if !byIDLinked {
			if cerr := pluginhost.CheckContainedStorageDir(base, srcByID); cerr != nil {
				return cerr
			}
		}
	}
	hasRealLegacy := false
	if legacyOwned {
		var lerr error
		hasRealLegacy, lerr = pluginhost.HasRealLegacyDir(base, id)
		if lerr != nil {
			return lerr
		}
	}
	_, destErr := os.Lstat(dest)
	if destErr != nil && !errors.Is(destErr, fs.ErrNotExist) {
		return destErr
	}
	hasDest := destErr == nil
	if !hasDest {
		if cerr := pluginhost.CheckContainedNamespaceDir(base, ".setaside", dest); cerr != nil {
			return cerr
		}
	}

	if hasDest {
		return reconcileExistingSetAsideDest(base, id, srcByID, srcLegacy, dest, hasByID, byIDLinked, hasRealLegacy)
	}
	if !hasByID && !hasRealLegacy {
		return pluginhost.RemoveOwnCompatLink(base, id)
	}
	if hasByID && hasRealLegacy {
		return fmt.Errorf("both %s and legacy %s exist; refusing to merge or overwrite", srcByID, srcLegacy)
	}
	src := srcByID
	fromByID := true
	if !hasByID {
		src = srcLegacy
		fromByID = false
	}
	if !(fromByID && byIDLinked) {
		hasEntries, err := dirHasAnyEntry(src)
		if err != nil {
			return err
		}
		if !hasEntries {
			if err := os.Remove(src); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if fromByID {
				if err := pluginhost.RemoveOwnCompatLink(base, id); err != nil {
					return err
				}
			}
			return atomicfile.SyncDir(filepath.Dir(src))
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	if err := pluginhost.CheckManagedStorageRoot(base, ".setaside"); err != nil {
		return err
	}
	if err := atomicfile.Rename(src, dest); err != nil {
		return err
	}
	if err := atomicfile.SyncDir(filepath.Dir(dest)); err != nil {
		return err
	}
	if err := atomicfile.SyncDir(filepath.Dir(src)); err != nil {
		return err
	}
	if fromByID {
		if err := pluginhost.RemoveOwnCompatLink(base, id); err != nil {
			return err
		}
	}
	return nil
}

func reconcileExistingSetAsideDest(base, id, srcByID, srcLegacy, dest string, hasByID, byIDLinked, hasRealLegacy bool) error {
	if hasByID {
		if byIDLinked {
			return fmt.Errorf("both linked %s and set-aside %s exist; refusing to overwrite", srcByID, dest)
		}
		hasEntries, err := dirHasAnyEntry(srcByID)
		if err != nil {
			return err
		}
		if hasEntries {
			return fmt.Errorf("both %s and set-aside %s exist; refusing to overwrite", srcByID, dest)
		}
		if err := os.Remove(srcByID); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if hasRealLegacy {
		hasEntries, err := dirHasAnyEntry(srcLegacy)
		if err != nil {
			return err
		}
		if hasEntries {
			return fmt.Errorf("both legacy %s and set-aside %s exist; refusing to overwrite", srcLegacy, dest)
		}
		if err := os.Remove(srcLegacy); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return pluginhost.RemoveOwnCompatLink(base, id)
}

func countStorageFiles(dir string) (int, error) {
	if dir == "" {
		return 0, nil
	}
	if linked, err := pluginhost.IsDirLink(dir); err != nil {
		return 0, err
	} else if linked {
		return 0, nil
	}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return nil
			}
			return werr
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	return n, err
}

func countPluginDirFiles(base, id string, legacyOwned bool) (int, error) {
	if base == "" {
		return 0, nil
	}
	n, err := countStorageFiles(pluginhost.PluginStorageDir(base, id))
	if err != nil {
		return 0, err
	}
	if legacyOwned {
		ln, err := countStorageFiles(pluginhost.PluginLegacyDir(base, id))
		if err != nil {
			return 0, err
		}
		n += ln
	}
	return n, nil
}

func clearDirEntries(base, dir string) error {
	if err := pluginhost.CheckContainedStorageDir(base, dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(dir, e.Name())
		linked, lerr := pluginhost.IsDirLink(child)
		if lerr != nil {
			return lerr
		}
		if linked {
			if err := os.Remove(child); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.RemoveAll(child); err != nil {
			return err
		}
	}
	return nil
}

func removePluginDirAndCompat(base, id string, active, legacyOwned bool) (int, error) {
	if base == "" {
		return 0, nil
	}
	if err := pluginhost.CheckManagedStorageRoot(base, ".by-id"); err != nil {
		return 0, err
	}
	removed := 0
	byID := pluginhost.PluginStorageDir(base, id)
	linked, err := pluginhost.IsDirLink(byID)
	if err != nil {
		return 0, err
	}
	if linked {
		if active {
			return 0, pluginhost.CheckContainedStorageDir(base, byID)
		}
		if err := os.Remove(byID); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
		if err := pluginhost.RemoveOwnCompatLink(base, id); err != nil {
			return 0, err
		}
	} else {
		if err := pluginhost.CheckContainedStorageDir(base, byID); err != nil {
			return 0, err
		}
		if n, err := countStorageFiles(byID); err != nil {
			return 0, err
		} else {
			removed += n
		}
		if active {
			if err := clearDirEntries(base, byID); err != nil {
				return 0, err
			}
		} else {
			if err := os.RemoveAll(byID); err != nil {
				return 0, err
			}
			if err := pluginhost.RemoveOwnCompatLink(base, id); err != nil {
				return 0, err
			}
		}
	}
	if !active && legacyOwned {
		legacy := pluginhost.PluginLegacyDir(base, id)
		if ln, err := countStorageFiles(legacy); err != nil {
			return 0, err
		} else {
			removed += ln
		}
		if err := os.RemoveAll(legacy); err != nil {
			return 0, err
		}
	}
	return removed, nil
}

func removeSetAsideDir(base, bucketID string) (int, error) {
	if base == "" || bucketID == "" {
		return 0, nil
	}
	if err := pluginhost.CheckManagedStorageRoot(base, ".setaside"); err != nil {
		return 0, err
	}
	dir := pluginhost.PluginSetAsideDir(base, bucketID)
	if linked, err := pluginhost.IsDirLink(dir); err != nil {
		return 0, err
	} else if linked {
		if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
		return 0, nil
	}
	if err := pluginhost.CheckContainedNamespaceDir(base, ".setaside", dir); err != nil {
		return 0, err
	}
	n, err := countStorageFiles(dir)
	if err != nil {
		return 0, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return 0, err
	}
	return n, nil
}

func (a *App) hasPendingKeyMarkers(id string) (bool, error) {
	a.ownersMu.Lock()
	defer a.ownersMu.Unlock()
	book, err := a.loadOwnersBookLocked()
	if err != nil {
		return false, err
	}
	if book == nil {
		return false, nil
	}
	rec := book.Plugins[id]
	return rec != nil && len(rec.PendingKeyMarkers) > 0, nil
}

func (a *App) recordPendingKeyMarkersInBookLocked(book *store.PluginOwnersBook, id string, names []string) error {
	if book == nil || len(names) == 0 {
		return nil
	}
	hadMap := book.Plugins != nil
	if !hadMap {
		book.Plugins = map[string]*store.PluginOwnerRecord{}
	}
	rec, existed := book.Plugins[id]
	var prev []string
	if !existed || rec == nil {
		rec = &store.PluginOwnerRecord{}
		book.Plugins[id] = rec
	} else {
		prev = append([]string(nil), rec.PendingKeyMarkers...)
	}
	seen := map[string]bool{}
	for _, n := range rec.PendingKeyMarkers {
		seen[n] = true
	}
	added := false
	for _, n := range names {
		if n != "" && !seen[n] {
			seen[n] = true
			rec.PendingKeyMarkers = append(rec.PendingKeyMarkers, n)
			added = true
		}
	}
	if !added {
		if !existed {
			delete(book.Plugins, id)
			if !hadMap && len(book.Plugins) == 0 {
				book.Plugins = nil
			}
		}
		return nil
	}
	sort.Strings(rec.PendingKeyMarkers)
	if err := a.saveOwnersBookLocked(book); err != nil {
		if !existed {
			delete(book.Plugins, id)
			if !hadMap && len(book.Plugins) == 0 {
				book.Plugins = nil
			}
		} else {
			rec.PendingKeyMarkers = prev
		}
		return err
	}
	return nil
}

func (a *App) clearPendingKeyMarkersInBookLocked(book *store.PluginOwnersBook, id string, cleared []string) error {
	if book == nil || len(cleared) == 0 {
		return nil
	}
	rec := book.Plugins[id]
	if rec == nil || len(rec.PendingKeyMarkers) == 0 {
		return nil
	}
	drop := make(map[string]bool, len(cleared))
	for _, n := range cleared {
		drop[n] = true
	}
	var remaining []string
	changed := false
	for _, n := range rec.PendingKeyMarkers {
		if drop[n] {
			changed = true
			continue
		}
		remaining = append(remaining, n)
	}
	if !changed {
		return nil
	}
	prev := rec.PendingKeyMarkers
	rec.PendingKeyMarkers = remaining
	deleted := false
	if ownerRecordEmpty(rec) {
		delete(book.Plugins, id)
		deleted = true
	}
	if err := a.saveOwnersBookLocked(book); err != nil {
		rec.PendingKeyMarkers = prev
		if deleted {
			if book.Plugins == nil {
				book.Plugins = map[string]*store.PluginOwnerRecord{}
			}
			book.Plugins[id] = rec
		}
		return err
	}
	return nil
}

func (a *App) retryPendingKeyMarkersInBookLocked(book *store.PluginOwnersBook, id, dirPath string) error {
	if book == nil || dirPath == "" {
		return nil
	}
	rec := book.Plugins[id]
	if rec == nil || len(rec.PendingKeyMarkers) == 0 {
		return nil
	}
	var profiles map[string]broker.AuthProfile
	a.cfgMu.RLock()
	if a.cfg != nil {
		profiles = a.cfg.Plugins.AuthProfiles
	}
	a.cfgMu.RUnlock()
	removeOwner := a.removeKeyOwnerMarker
	if removeOwner == nil {
		removeOwner = os.Remove
	}
	var remaining []string
	var errs []error
	changed := false
	for _, profName := range rec.PendingKeyMarkers {
		if _, configured := profiles[profName]; configured {

			changed = true
			continue
		}
		keyPath := filepath.Join(dirPath, profName+".key")
		if _, lerr := os.Lstat(keyPath); lerr == nil {

			changed = true
			continue
		} else if !errors.Is(lerr, os.ErrNotExist) {
			remaining = append(remaining, profName)
			errs = append(errs, fmt.Errorf("inspect key file %s before marker cleanup: %w", keyPath, lerr))
			continue
		}
		m, present, merr := readKeyOwnerMarker(dirPath, profName)
		if merr != nil {
			remaining = append(remaining, profName)
			errs = append(errs, merr)
			continue
		}
		if !present || m.owner != id {

			changed = true
			continue
		}
		if rerr := removeOwner(keyOwnerPath(dirPath, profName)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			remaining = append(remaining, profName)
			errs = append(errs, fmt.Errorf("remove key owner marker for %s: %w", profName, rerr))
			continue
		}
		changed = true
	}
	if changed {
		prev := rec.PendingKeyMarkers
		rec.PendingKeyMarkers = remaining
		deleted := false
		if ownerRecordEmpty(rec) {
			delete(book.Plugins, id)
			deleted = true
		}
		if serr := a.saveOwnersBookLocked(book); serr != nil {
			rec.PendingKeyMarkers = prev
			if deleted {
				if book.Plugins == nil {
					book.Plugins = map[string]*store.PluginOwnerRecord{}
				}
				book.Plugins[id] = rec
			}
			errs = append(errs, serr)
		}
	}
	return errors.Join(errs...)
}

func (a *App) clearPriorPermissionsNoBroadcast(book *store.PluginOwnersBook, id, credDir string) (bool, error) {
	published, postPubErr, prePubErr := a.revokePluginConfigAndKeysNoBroadcast(book, id, credDir, nil)
	if prePubErr != nil {
		return false, prePubErr
	}
	return published, postPubErr
}

func (a *App) revokePluginConfigAndKeysNoBroadcast(book *store.PluginOwnersBook, id, dirPath string, ap *pluginhost.ActivePlugin) (published bool, postPubErr, prePubErr error) {
	if !a.hasConfig() {
		return false, nil, nil
	}
	a.providers.custody.mu.Lock()
	defer a.providers.custody.mu.Unlock()
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.cfg == nil {
		return false, nil, nil
	}
	var owned []ownedPastedKey
	if dirPath != "" && len(a.cfg.Plugins.AuthProfiles) > 0 {
		var inspectErrs []string
		var oerr error
		owned, inspectErrs, oerr = ownedPastedKeysForWithDir(*a.cfg, dirPath, ap, id)
		if oerr != nil && !errors.Is(oerr, errNoIdentityDir) {
			return false, nil, oerr
		}
		if len(inspectErrs) > 0 {
			return false, nil, fmt.Errorf("pasted key ownership for %s could not be verified: %s", id, strings.Join(inspectErrs, "; "))
		}
	}
	_, hasGrant := a.cfg.Plugins.Grants[id]
	if !hasGrant && len(owned) == 0 {
		return false, nil, nil
	}
	removeKey := atomicfile.Remove
	if a.testUninstallRemoveKey != nil {
		removeKey = a.testUninstallRemoveKey
	}
	removeOwner := a.removeKeyOwnerMarker
	if removeOwner == nil {
		removeOwner = os.Remove
	}
	ownedNames := make([]string, 0, len(owned))
	for _, k := range owned {

		ownerPath := keyOwnerPath(dirPath, k.name)
		_, present, merr := readKeyOwnerMarker(dirPath, k.name)
		if merr != nil {
			return false, nil, merr
		}
		if !present {
			if keyBytes, rerr := os.ReadFile(k.path); rerr == nil {
				ownerBytes, ferr := formatKeyOwnerMarker(id, keyBytes)
				if ferr != nil {
					return false, nil, fmt.Errorf("prepare key owner marker for %s: %w", k.name, ferr)
				}
				if werr := oauth.WritePrivateFile(ownerPath, ownerBytes); werr != nil {
					return false, nil, fmt.Errorf("persist key owner marker for %s: %w", k.name, werr)
				}
			} else if !errors.Is(rerr, os.ErrNotExist) {
				return false, nil, fmt.Errorf("read key file %s: %w", k.path, rerr)
			}
		}
		ownedNames = append(ownedNames, k.name)
	}

	if len(ownedNames) > 0 {
		if err := a.recordPendingKeyMarkersInBookLocked(book, id, ownedNames); err != nil {
			return false, nil, fmt.Errorf("record pending key markers for %s: %w", id, err)
		}
	}
	droppedNames := make(map[string]bool, len(owned))
	for _, k := range owned {
		if err := removeKey(k.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, nil, fmt.Errorf("remove key file %s: %w", k.path, err)
		}
		droppedNames[k.name] = true
	}
	candidate := *a.cfg
	if hasGrant {
		grants := copyGrants(candidate.Plugins.Grants)
		delete(grants, id)
		if len(grants) == 0 {
			grants = nil
		}
		candidate.Plugins.Grants = grants
	}
	if len(droppedNames) > 0 {
		profiles := make(map[string]broker.AuthProfile, len(candidate.Plugins.AuthProfiles))
		for k, v := range candidate.Plugins.AuthProfiles {
			if !droppedNames[k] {
				profiles[k] = v
			}
		}
		if len(profiles) == 0 {
			profiles = nil
		}
		candidate.Plugins.AuthProfiles = profiles
		for _, k := range owned {
			for _, sk := range k.keys {
				candidate.Plugins.Settings = withSetting(candidate.Plugins.Settings, id, sk, "")
			}
		}
	}
	persistFn := saveConfig
	if a.testUninstallPersist != nil {
		persistFn = a.testUninstallPersist
	}
	var perr error
	if candidate.SourcePath == "" && a.testUninstallPersist == nil {
		*a.cfg = candidate
		published = true
	} else {
		published, perr = a.persistLocked(&candidate, persistFn)
		if !published && perr != nil {
			return false, nil, perr
		}
	}
	if a.testAfterRevokeConfigPublish != nil {
		if ierr := a.testAfterRevokeConfigPublish(id); ierr != nil {
			return published, errors.Join(perr, ierr), nil
		}
	}

	var markerErrs []error
	if perr != nil {
		markerErrs = append(markerErrs, perr)
	}
	clearedMarkers := make([]string, 0, len(owned))
	for _, k := range owned {
		if err := removeOwner(keyOwnerPath(dirPath, k.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			markerErrs = append(markerErrs, fmt.Errorf("remove key owner marker for %s: %w", k.name, err))
			continue
		}
		clearedMarkers = append(clearedMarkers, k.name)
	}
	if len(clearedMarkers) > 0 {
		if cerr := a.clearPendingKeyMarkersInBookLocked(book, id, clearedMarkers); cerr != nil {
			markerErrs = append(markerErrs, cerr)
		}
	}
	return published, errors.Join(markerErrs...), nil
}

func (a *App) clearAllPluginSettingsNoBroadcast(id string) (bool, error) {
	if !a.hasConfig() {
		return false, nil
	}
	published := false
	err := func() error {
		a.providers.custody.mu.Lock()
		defer a.providers.custody.mu.Unlock()
		a.cfgMu.Lock()
		defer a.cfgMu.Unlock()
		if a.cfg == nil || len(a.cfg.Plugins.Settings[id]) == 0 {
			return nil
		}
		candidate := *a.cfg
		next := make(map[string]map[string]any, len(candidate.Plugins.Settings))
		for pid, vals := range candidate.Plugins.Settings {
			if pid != id {
				next[pid] = vals
			}
		}
		if len(next) == 0 {
			next = nil
		}
		candidate.Plugins.Settings = next
		if candidate.SourcePath == "" {
			*a.cfg = candidate
			published = true
			return nil
		}
		var perr error
		published, perr = a.persistLocked(&candidate, saveConfig)
		return perr
	}()
	return published, err
}

func (a *App) knownStoredCandidateIDs(book *store.PluginOwnersBook, existing map[string]bool, addStoredErr func(string)) []string {
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !strings.Contains(id, "@") {
			seen[id] = true
		}
	}
	for id := range existing {
		add(id)
	}
	if book != nil {
		for id := range book.Plugins {
			add(id)
		}
		for id := range book.UpgradeSlots {
			add(id)
		}
		for id := range book.UpgradePlatform {
			add(id)
		}
		for id := range book.UpgradeT0Hashes {
			add(id)
		}
	}
	if a.hasConfig() {
		cfg := a.configSnapshot()
		for id := range cfg.Plugins.Settings {
			add(id)
		}
		for id := range cfg.Plugins.Grants {
			add(id)
		}
	}
	for id := range a.installedReleases() {
		add(id)
	}
	if cat := a.catalog.Current(); cat != nil {
		for _, e := range cat.Plugins {
			add(e.ID)
		}
	}
	if a.store != nil {
		if ids, err := a.store.PluginReceiptIDs(); err == nil {
			for _, id := range ids {
				add(id)
			}
		}
	}
	knownLegacyNames := map[string]bool{}
	for id := range seen {
		if tok := filepath.Base(pluginhost.PluginLegacyDir("x", id)); tok != "" && tok != "." {
			knownLegacyNames[tok] = true
		}
	}
	dataBase, modelsBase := a.pluginStorageDirs()
	for _, root := range []struct {
		label string
		dir   string
	}{
		{"plugin data", dataBase},
		{"plugin models", modelsBase},
	} {
		if root.dir == "" {
			continue
		}
		entries, err := readPluginStorageRoot(root.dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {

				err = pluginStorageRootAbsent(root.dir, err)
			}
			if err != nil && addStoredErr != nil {
				addStoredErr(fmt.Sprintf("%s directory could not be listed: %v", root.label, err))
			}
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") || !packagefmt.ValidManifestID(name) {
				continue
			}

			if e.Type()&fs.ModeSymlink != 0 || !e.IsDir() || knownLegacyNames[name] {
				continue
			}
			add(name)
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (c *configChange) markPluginTouched(id string) {
	if c.pluginTouched == nil {
		c.pluginTouched = map[string]bool{}
	}
	c.pluginTouched[id] = true
}

func (c *configChange) recordGrantCommitTarget(id string, target pluginSubjectTarget) {
	if target.Subject == "" {
		return
	}
	if c.grantCommitTargets == nil {
		c.grantCommitTargets = map[string]pluginSubjectTarget{}
	}
	c.grantCommitTargets[id] = target
}

func (c *configChange) recordGrantShrinkTarget(id string) {
	if c.grantShrinkTargets == nil {
		c.grantShrinkTargets = map[string]bool{}
	}
	c.grantShrinkTargets[id] = true
}

func (c *configChange) decodeExpectSubjects() error {
	keys := make([]string, 0)
	for k := range c.changes {
		if strings.HasPrefix(k, "plugins.expect_subject.") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		id := strings.TrimPrefix(key, "plugins.expect_subject.")
		if id == "" || !plainName(id) {
			return fmt.Errorf("%s: invalid plugin id", key)
		}
		s, err := changeString(key, c.changes[key])
		if err != nil {
			return err
		}
		if !validPluginSubject(s) {
			return fmt.Errorf("%s: invalid plugin subject %q", key, s)
		}
		if c.expectSubjects == nil {
			c.expectSubjects = map[string]string{}
		}
		c.expectSubjects[id] = s
	}
	return nil
}

func (c *configChange) resolvePluginTarget(id string) (pluginSubjectTarget, bool) {
	if t, ok := c.verifiedSubjects[id]; ok && t.Subject != "" {
		return t, true
	}
	if ap := c.a.activePlugin(id); ap != nil {
		return pluginTargetOf(ap)
	}
	return pluginSubjectTarget{}, false
}

func (c *configChange) expectSubjectCheck(id string, require bool) (pluginSubjectTarget, bool, error) {
	want, hasWant := c.expectSubjects[id]
	target, hasTarget := c.resolvePluginTarget(id)
	if hasWant {
		if !hasTarget {
			return pluginSubjectTarget{}, false, fmt.Errorf("plugin %s is no longer active; refresh the Plugins page before saving", id)
		}
		if target.Subject != want {
			return pluginSubjectTarget{}, false, fmt.Errorf("plugin %s changed since this card was rendered (expected %s, active %s); refresh the Plugins page before saving", id, want, target.Subject)
		}
		return target, true, nil
	}
	if require {
		return pluginSubjectTarget{}, false, fmt.Errorf("plugin %s: refresh the Plugins page before saving permissions (missing plugin publisher binding)", id)
	}
	return target, hasTarget, nil
}

func (c *configChange) verifyExpectSubjects() error {
	if len(c.expectSubjects) == 0 {
		return nil
	}
	ids := make([]string, 0, len(c.expectSubjects))
	for id := range c.expectSubjects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !c.pluginTouched[id] {
			return fmt.Errorf("plugins.expect_subject.%s cannot be sent without a grant or setting for %s", id, id)
		}
		if _, _, err := c.expectSubjectCheck(id, true); err != nil {
			return err
		}
	}
	return nil
}

func (c *configChange) prepareGrantBase(id string, target pluginSubjectTarget, hasTarget bool) {
	if c.grantReset[id] {
		return
	}
	if c.grantReset == nil {
		c.grantReset = map[string]bool{}
	}
	c.grantReset[id] = true
	if !hasTarget {
		return
	}
	origG, hasOrig := c.orig.Plugins.Grants[id]
	if !hasOrig || origG.IsAllEmpty() {
		return
	}
	if c.a.grantBoundToTarget(id, origG, target) {
		return
	}
	next := copyGrants(c.cfg.Plugins.Grants)
	delete(next, id)
	if len(next) == 0 {
		next = nil
	}
	c.cfg.Plugins.Grants = next
}

func (c *configChange) needsOwnersLock() bool {
	return len(c.grantCommitTargets) > 0 || len(c.grantShrinkTargets) > 0 || len(c.expectSubjects) > 0
}

func (c *configChange) commitWithOwners() error {
	c.a.ownersMu.Lock()
	defer c.a.ownersMu.Unlock()
	book, err := c.a.loadOwnersBookLocked()
	if err != nil {
		return fmt.Errorf("read plugin ownership before saving: %w", err)
	}
	for id, want := range c.expectSubjects {
		if rec := book.Plugins[id]; rec != nil && recordSubject(rec) != "" && recordSubject(rec) != want {
			return fmt.Errorf("plugin %s changed while saving (expected %s, current %s); refresh the Plugins page before saving", id, want, recordSubject(rec))
		}
	}
	for id, target := range c.grantCommitTargets {
		if rec := book.Plugins[id]; rec != nil && recordSubject(rec) != "" && recordSubject(rec) != target.Subject {
			return fmt.Errorf("plugin %s changed while saving (expected %s, current %s); refresh the Plugins page before saving", id, target.Subject, recordSubject(rec))
		}
	}
	commitErr := c.commitConfigLocked()
	if !c.configPublished {
		return commitErr
	}
	if len(c.grantCommitTargets) == 0 && len(c.grantShrinkTargets) == 0 {
		return commitErr
	}
	if book.Plugins == nil {
		book.Plugins = map[string]*store.PluginOwnerRecord{}
	}
	dirty := false
	commitIDs := make([]string, 0, len(c.grantCommitTargets))
	for id := range c.grantCommitTargets {
		commitIDs = append(commitIDs, id)
	}
	sort.Strings(commitIDs)
	for _, id := range commitIDs {
		target := c.grantCommitTargets[id]
		rec := book.Plugins[id]
		if rec == nil {
			rec = &store.PluginOwnerRecord{}
		}
		setRecordDataOwner(rec, target.Tier, target.PublisherID, target.PackageHash)
		rec.Unowned = false
		rec.GrantOwner = grantOwnerFor(target, c.cfg.Plugins.Grants[id])
		rec.GrantsWithheld = nil
		if ownerRecordEmpty(rec) {
			delete(book.Plugins, id)
		} else {
			book.Plugins[id] = rec
		}
		clearUpgradeEligibility(book, id)
		dirty = true
	}
	shrinkIDs := make([]string, 0, len(c.grantShrinkTargets))
	for id := range c.grantShrinkTargets {
		if _, already := c.grantCommitTargets[id]; !already {
			shrinkIDs = append(shrinkIDs, id)
		}
	}
	sort.Strings(shrinkIDs)
	for _, id := range shrinkIDs {
		rec := book.Plugins[id]
		if rec == nil || rec.GrantOwner == nil {
			continue
		}
		origG := c.orig.Plugins.Grants[id]
		if origG.IsAllEmpty() || origG.Digest() != rec.GrantOwner.GrantDigest {
			continue
		}
		newG := c.cfg.Plugins.Grants[id]
		if newG.IsAllEmpty() {
			rec.GrantOwner = nil
		} else {
			goCopy := *rec.GrantOwner
			goCopy.GrantDigest = newG.Digest()
			rec.GrantOwner = &goCopy
		}
		if ownerRecordEmpty(rec) {
			delete(book.Plugins, id)
		} else {
			book.Plugins[id] = rec
		}
		dirty = true
	}
	if dirty {
		if oerr := c.a.saveOwnersBookLocked(book); oerr != nil {
			c.ownerSaveErr = oerr
			return errors.Join(commitErr, fmt.Errorf("persist plugin grant ownership: %w", oerr))
		}
	}
	return commitErr
}

func (a *App) verifyRecordSubjectLocked(id, wantSubject string) error {
	if wantSubject == "" {
		return nil
	}
	book, err := a.loadOwnersBookLocked()
	if err != nil {
		return fmt.Errorf("read plugin ownership: %w", err)
	}
	if rec := book.Plugins[id]; rec != nil && recordSubject(rec) != "" && recordSubject(rec) != wantSubject {
		return fmt.Errorf("plugin %s changed while saving (expected %s, current %s); refresh the Plugins page before saving", id, wantSubject, recordSubject(rec))
	}
	return nil
}

func (a *App) commitGrantOwnerLocked(id string, target pluginSubjectTarget, g broker.Grant) error {
	if target.Subject == "" {
		return nil
	}
	book, err := a.loadOwnersBookLocked()
	if err != nil {
		return err
	}
	if book.Plugins == nil {
		book.Plugins = map[string]*store.PluginOwnerRecord{}
	}
	rec := book.Plugins[id]
	if rec == nil {
		rec = &store.PluginOwnerRecord{}
	}
	setRecordDataOwner(rec, target.Tier, target.PublisherID, target.PackageHash)
	rec.Unowned = false
	rec.GrantOwner = grantOwnerFor(target, g)
	rec.GrantsWithheld = nil
	if ownerRecordEmpty(rec) {
		delete(book.Plugins, id)
	} else {
		book.Plugins[id] = rec
	}
	clearUpgradeEligibility(book, id)
	return a.saveOwnersBookLocked(book)
}

func (a *App) recomputeBoundGrantDigestLocked(id string, origG, newG broker.Grant) error {
	if origG.IsAllEmpty() {
		return nil
	}
	book, err := a.loadOwnersBookLocked()
	if err != nil {
		return err
	}
	rec := book.Plugins[id]
	if rec == nil || rec.GrantOwner == nil || rec.GrantOwner.GrantDigest != origG.Digest() {
		return nil
	}
	if newG.IsAllEmpty() {
		rec.GrantOwner = nil
	} else {
		goCopy := *rec.GrantOwner
		goCopy.GrantDigest = newG.Digest()
		rec.GrantOwner = &goCopy
	}
	if ownerRecordEmpty(rec) {
		delete(book.Plugins, id)
	}
	return a.saveOwnersBookLocked(book)
}

var readPluginStorageRoot = os.ReadDir

func pluginStorageRootAbsent(dir string, listErr error) error {
	for p := dir; ; {
		info, err := os.Lstat(p)
		if err == nil {
			if reason := notAFolderForStorage(p, info); reason != "" {
				return fmt.Errorf("%s is there (%s) and is not a folder", p, reason)
			}
			if p == dir {
				return listErr
			}
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return nil
		}
		p = parent
	}
}

func notAFolderForStorage(p string, info fs.FileInfo) string {
	if info.IsDir() {
		return ""
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Stat(p)
		switch {
		case err == nil && target.IsDir():
			return ""
		case err == nil:
			return "a link to something that is not a folder"
		case errors.Is(err, fs.ErrNotExist):
			return "a link to nothing"
		default:
			return fmt.Sprintf("a link that could not be followed: %v", err)
		}
	}
	if info.Mode().IsRegular() {
		return "a file"
	}
	return info.Mode().Type().String()
}
