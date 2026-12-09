package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/tools"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

const maxCatalogPackageBytes = 512 << 20

type packageFetch func(ctx context.Context, url string, w io.Writer) (int64, error)

func (a *App) effectiveCatalogURL() string {
	if u := strings.TrimSpace(a.configSnapshot().Plugins.CatalogURL); u != "" {
		return u
	}
	return plugincatalog.DefaultCatalogURL
}

func (a *App) catalogState() (url, fetchedAt, refusal string) {
	url = a.effectiveCatalogURL()
	fetchedAt, refusal = a.catalog.State()
	return
}

func (a *App) catalogChanged() {
	if a.dashboard == nil {
		return
	}
	a.dashboard.BroadcastStatus()
	a.dashboard.BroadcastConfig()
}

func (a *App) catalogRefreshEvery() time.Duration {
	return time.Duration(plugincatalog.HeldRefreshMinutes(a.configSnapshot().Plugins.CatalogRefreshMinutes)) * time.Minute
}

func (a *App) catalogLimits() plugincatalog.LimitsConfig {
	p := a.configSnapshot().Plugins
	return plugincatalog.LimitsConfig{MaxIndexBytes: p.CatalogMaxIndexBytes, MaxSignatureBytes: p.CatalogMaxSignatureBytes,
		FetchTimeoutSeconds: p.CatalogFetchTimeoutSeconds, RefreshTimeoutSeconds: p.CatalogRefreshTimeoutSeconds,
		FirstRefreshSeconds: p.CatalogFirstRefreshSeconds}
}

func (a *App) catalogRefreshed(err error) {
	a.catalogChanged()
	if err == nil {
		a.resumeDownloads("the plugin catalog was fetched")
	}
}

func (a *App) pluginsState(c *Config) dashboard.PluginsState {
	url, at, refusal := a.catalogState()
	pending := a.pluginPendingViews()
	views := a.catalogViewsFrom(pending)
	markPendingUpdates(pending, views)
	state := dashboard.PluginsState{
		Autoload: c.Plugins.Autoload, Skips: a.pluginSkipViews(), Pending: pending, Installed: a.pluginViews(c), Catalog: views,
		CatalogURL: url, CatalogDir: c.Plugins.CatalogDir, CatalogFetchedAt: at, CatalogError: refusal,
		CatalogRefreshMinutes: plugincatalog.HeldRefreshMinutes(c.Plugins.CatalogRefreshMinutes),
		CatalogUpdates:        countUpdates(views),
		ContextProviders:      c.Plugins.ContextProviders,
		ContextTimeoutMs:      c.Plugins.ContextTimeoutMs,
		Runtime: &dashboard.RuntimeLimitsView{
			MaxInstalledBytes: c.Plugins.Runtime.MaxInstalledBytes, MaxFiles: c.Plugins.Runtime.MaxFiles,
			MaxFileBytes: c.Plugins.Runtime.MaxFileBytes, MaxCompressedBytes: c.Plugins.Runtime.MaxCompressedBytes,
			MaxDepth: c.Plugins.Runtime.MaxDepth, RootsKept: c.Plugins.Runtime.RootsKept,
			MaxStartupMS: c.Plugins.Runtime.MaxStartupMS,
			StopMS:       c.Plugins.Runtime.StopMS, HandOverMS: c.Plugins.Runtime.HandOverMS,
			SessionControlMS: c.Plugins.Runtime.SessionControlMS, RestartAttempts: c.Plugins.Runtime.RestartAttempts,
			DiskFloorPercent: c.Plugins.Runtime.DiskFloorPercent, DiskFloorCapMB: c.Plugins.Runtime.DiskFloorCapMB,
		},
		Machine: a.machineView(),
	}

	catalog, oauthErr := a.oauthContracts()
	state.AuthProfiles = a.authProfileViewsFrom(c, catalog, oauthErr)
	if oauthErr != nil {
		state.ProvidersError = oauthErr.Error()
	} else {
		state.Providers = providerViewsFrom(catalog)
	}
	state.Stored, state.StoredError = a.pluginStoredViews()
	state.StoredReplacedDays = int(c.Plugins.Runtime.replacedMemoryWindow() / (24 * time.Hour))
	if said := a.storedRemoved.Load(); said != nil {
		state.StoredRemoved = *said
	}
	state.StoredDataSyncPending = a.hasPendingDataSync()
	a.markStoredInstalled(state.Stored, state.Pending)
	return state
}

func (a *App) pluginDataBaseDir(c *Config) string {
	if opts := a.pluginOptions(); opts != nil && opts.PluginDataDir != "" {
		return opts.PluginDataDir
	}
	if c != nil && c.Identity.LedgerPath != "" {
		return filepath.Join(identityDataDir(c.Identity.LedgerPath), "plugins-data")
	}
	return ""
}

func (a *App) pluginStoredViews() ([]dashboard.PluginStoredView, string) {
	var c *Config
	a.cfgMu.RLock()
	if a.cfg != nil {
		snap := *a.cfg
		c = &snap
	}
	a.cfgMu.RUnlock()
	byID := map[string]*dashboard.PluginStoredView{}
	ensure := func(id string) *dashboard.PluginStoredView {
		v := byID[id]
		if v == nil {
			v = &dashboard.PluginStoredView{ID: id}
			byID[id] = v
		}
		return v
	}

	var storedErrs []string
	seenStoredErr := map[string]bool{}
	addStoredErr := func(msg string) {
		if msg == "" || seenStoredErr[msg] {
			return
		}
		seenStoredErr[msg] = true
		storedErrs = append(storedErrs, msg)
	}
	receipts := map[string]int{}
	sqlByID := map[string]store.PluginStored{}
	var book *store.PluginOwnersBook
	if a.store != nil {
		stored, err := a.store.PluginsStored()
		if err != nil {
			addStoredErr(fmt.Sprintf("what plugins have stored here could not be read: %v", err))
		} else {
			for _, p := range stored {
				sqlByID[p.PluginID] = p
				if strings.Contains(p.PluginID, "@setaside-") {
					continue
				}
				v := ensure(p.PluginID)
				v.Memories, v.Replaced, v.Keys = p.Memories, p.Replaced, p.Keys
			}
		}
		rc, rerr := a.store.PluginReceiptCounts()
		if rerr != nil {
			addStoredErr(fmt.Sprintf("plugin host receipts could not be read: %v", rerr))
		} else {
			receipts = rc
		}
		a.ownersMu.Lock()
		b, berr := a.loadOwnersBookLocked()
		a.ownersMu.Unlock()
		if berr != nil {
			addStoredErr(fmt.Sprintf("plugin ownership metadata could not be read: %v", berr))
		} else {
			book = b
		}
	}

	dataBase := a.pluginDataBaseDir(c)
	_, modelsBase := a.pluginStorageDirs()
	candidateIDs, installedSet, pendingSet, scan, scanOK, orphanMarkers := a.collectStoredCandidates(c, byID, receipts, book, dataBase, addStoredErr)

	var inv legacyInventory
	invOK := false
	var stateClaimants []string
	if a.store != nil {
		var invErr error
		inv, invErr = a.collectLegacyInventory(a.lifetime(), candidateIDs...)
		if invErr != nil {
			addStoredErr(fmt.Sprintf("legacy plugin storage inventory could not be read: %v", invErr))
		} else {
			invOK = true
		}
		stateClaimants = a.stateClaimantIDs(book)
	}

	knownLeaves := map[string]bool{}
	claimedOwnedProfiles := map[string]bool{}
	pastedKeyErrRecorded := false
	for _, id := range candidateIDs {
		if dataBase != "" {
			knownLeaves[pluginhost.PluginStorageLeaf(id)] = true
			files, bytes, derr := pluginhost.PluginDataUsage(dataBase, id)
			if derr != nil {
				addStoredErr(fmt.Sprintf("plugin data files for %s could not be inspected: %v", id, derr))
			} else if files > 0 || bytes > 0 {
				v := ensure(id)
				v.DataFiles, v.DataBytes, v.Files = files, bytes, files
			} else if orphanMarkers[id] {
				v := ensure(id)
				v.DataMarkerPending = true
			}
		}
		if a.store != nil {
			a.populateOwnerStoredExtras(ensure, c, id, dataBase, modelsBase, inv, invOK, stateClaimants, installedSet[id] || pendingSet[id], addStoredErr)
		}
		if c != nil && (c.Identity.LedgerPath != "" || len(c.Plugins.AuthProfiles) > 0) {
			owned, inspectErrs, oerr := a.ownedPastedKeysFor(*c, id)
			if oerr != nil {
				if !pastedKeyErrRecorded {
					addStoredErr(fmt.Sprintf("pasted plugin keys could not be inspected: %v", oerr))
					pastedKeyErrRecorded = true
				}
			} else {
				for _, ie := range inspectErrs {
					addStoredErr(ie)
				}
				if len(owned) > 0 {
					v := ensure(id)
					v.PastedKeys = len(owned)
					names := make([]string, 0, len(owned))
					for _, k := range owned {
						claimedOwnedProfiles[k.name] = true
						names = append(names, k.name)
					}
					v.PastedKeyNames = names
				}
			}
		}
	}

	if c != nil && c.Identity.LedgerPath != "" {
		dir := profilesDir(c.Identity.LedgerPath)
		retained, inspectErrs := retainedUnownedKeyProfiles(*c, dir, claimedOwnedProfiles, installedSet, pendingSet)
		for _, ie := range inspectErrs {
			addStoredErr(ie)
		}
		if len(retained) > 0 {
			addStoredErr(fmt.Sprintf("unattributed retained key profile(s) on disk under %s (%s) cannot be removed here automatically; inspect or remove them in config.json and credentials/profiles",
				dir, strings.Join(retained, ", ")))
		}
	}

	if scanOK {
		for _, e := range unidentifiedPluginDataErrors(dataBase, scan, knownLeaves) {
			addStoredErr(e)
		}
	}

	views := make([]dashboard.PluginStoredView, 0, len(byID))
	for _, id := range candidateIDs {
		if v, ok := byID[id]; ok {
			v.Receipts = receipts[id]
			views = append(views, *v)
		}
	}
	if a.store != nil {
		views = a.appendSetAsideStoredViews(views, book, sqlByID, dataBase, modelsBase, addStoredErr)
	}
	sortPluginStoredViews(views)
	storedErr := strings.Join(storedErrs, "; ")
	if len(views) == 0 {
		return nil, storedErr
	}
	return views, storedErr
}

func (a *App) collectStoredCandidates(
	c *Config,
	byID map[string]*dashboard.PluginStoredView,
	receipts map[string]int,
	book *store.PluginOwnersBook,
	dataBase string,
	addStoredErr func(string),
) ([]string, map[string]bool, map[string]bool, pluginhost.PluginDataScan, bool, map[string]bool) {
	candidates := map[string]bool{}
	addCandidate := func(id string) {
		if id != "" && !strings.Contains(id, "@setaside-") {
			candidates[id] = true
		}
	}
	for id := range byID {
		addCandidate(id)
	}
	for id := range receipts {
		addCandidate(id)
	}
	installedSet := map[string]bool{}
	for id := range a.installedReleases() {
		installedSet[id] = true
		addCandidate(id)
	}
	pendingSet := map[string]bool{}
	for _, p := range a.pluginPendingViews() {
		pendingSet[p.ID] = true
		addCandidate(p.ID)
	}
	if cat := a.catalog.Current(); cat != nil {
		for _, e := range cat.Plugins {
			addCandidate(e.ID)
		}
	}
	if c != nil {
		for id := range c.Plugins.Settings {
			addCandidate(id)
		}
		for id := range c.Plugins.Grants {
			addCandidate(id)
		}
		if c.Identity.LedgerPath != "" {
			owners, markerErrs := scanKeyOwnerMarkers(*c, profilesDir(c.Identity.LedgerPath))
			for _, ownerID := range owners {
				addCandidate(ownerID)
			}
			for _, me := range markerErrs {
				addStoredErr(me)
			}
		}
	}
	var scan pluginhost.PluginDataScan
	var scanOK bool
	orphanMarkers := map[string]bool{}
	if dataBase != "" {
		var derr error
		scan, derr = pluginhost.ScanPluginData(dataBase)
		if derr != nil {
			addStoredErr(fmt.Sprintf("plugin data files could not be listed: %v", derr))
		} else {
			scanOK = true
			for _, id := range scan.IDs {
				addCandidate(id)
			}
			for _, id := range scan.OrphanMarkerIDs {
				orphanMarkers[id] = true
			}
		}
	}
	for _, id := range a.knownStoredCandidateIDs(book, candidates, addStoredErr) {
		addCandidate(id)
	}
	candidateIDs := make([]string, 0, len(candidates))
	for id := range candidates {
		candidateIDs = append(candidateIDs, id)
	}
	sort.Strings(candidateIDs)
	return candidateIDs, installedSet, pendingSet, scan, scanOK, orphanMarkers
}

func sortPluginStoredViews(views []dashboard.PluginStoredView) {
	sort.Slice(views, func(i, j int) bool {
		ki, kj := views[i].ID, views[j].ID
		if views[i].ForPlugin != "" {
			ki = views[i].ForPlugin
		}
		if views[j].ForPlugin != "" {
			kj = views[j].ForPlugin
		}
		if ki != kj {
			return ki < kj
		}
		if views[i].SetAside != views[j].SetAside {
			return !views[i].SetAside
		}
		return views[i].ID < views[j].ID
	})
}

func (a *App) populateOwnerStoredExtras(ensure func(string) *dashboard.PluginStoredView, c *Config, id, dataBase, modelsBase string, inv legacyInventory, invOK bool, stateClaimants []string, activeOrPending bool, addStoredErr func(string)) {
	if invOK {
		dataLegacyStatus, derr := a.resolveLegacyOwnership(dataBase, id, inv, stateClaimants)
		if derr != nil {
			addStoredErr(fmt.Sprintf("legacy plugin data ownership for %s could not be verified: %v", id, derr))
		} else if dataLegacyStatus == pluginhost.LegacyDirOwned {
			if ln, lerr := countStorageFiles(pluginhost.PluginLegacyDir(dataBase, id)); lerr != nil {
				addStoredErr(fmt.Sprintf("legacy plugin data files for %s could not be inspected: %v", id, lerr))
			} else if ln > 0 {
				v := ensure(id)
				v.Files += ln
			}
		}
		modelsLegacyStatus, merr := a.resolveLegacyOwnership(modelsBase, id, inv, stateClaimants)
		if merr != nil {
			addStoredErr(fmt.Sprintf("legacy plugin models ownership for %s could not be verified: %v", id, merr))
		} else if models, cerr := countPluginDirFiles(modelsBase, id, modelsLegacyStatus == pluginhost.LegacyDirOwned); cerr != nil {
			addStoredErr(fmt.Sprintf("plugin model files for %s could not be inspected: %v", id, cerr))
		} else if models > 0 {
			v := ensure(id)
			v.Models = models
		}
	} else if models, cerr := countPluginDirFiles(modelsBase, id, false); cerr != nil {
		addStoredErr(fmt.Sprintf("plugin model files for %s could not be inspected: %v", id, cerr))
	} else if models > 0 {
		v := ensure(id)
		v.Models = models
	}
	if !activeOrPending && c != nil {
		if n := len(c.Plugins.Settings[id]); n > 0 {
			v := ensure(id)
			v.Settings = n
		}
	}
}

func (a *App) appendSetAsideStoredViews(views []dashboard.PluginStoredView, book *store.PluginOwnersBook, sqlByID map[string]store.PluginStored, dataBase, modelsBase string, addStoredErr func(string)) []dashboard.PluginStoredView {
	type setAsideMeta struct {
		forPlugin string
		sa        store.PluginSetAside
	}
	setAsideByBucket := map[string]setAsideMeta{}
	if book != nil {
		for pid, rec := range book.Plugins {
			if rec == nil {
				continue
			}
			for _, sa := range rec.SetAside {
				if sa.BucketID != "" {
					setAsideByBucket[sa.BucketID] = setAsideMeta{forPlugin: pid, sa: sa}
				}
			}
			if rec.PendingSetAside != nil && rec.PendingSetAside.BucketID != "" {
				if _, exists := setAsideByBucket[rec.PendingSetAside.BucketID]; !exists {
					setAsideByBucket[rec.PendingSetAside.BucketID] = setAsideMeta{forPlugin: pid, sa: *rec.PendingSetAside}
				}
			}
		}
	}
	for id := range sqlByID {
		if _, known := setAsideByBucket[id]; !known && strings.Contains(id, "@setaside-") {
			parent, _, _ := strings.Cut(id, "@setaside-")
			setAsideByBucket[id] = setAsideMeta{forPlugin: parent, sa: store.PluginSetAside{BucketID: id}}
		}
	}
	buckets := make([]string, 0, len(setAsideByBucket))
	for b := range setAsideByBucket {
		buckets = append(buckets, b)
	}
	sort.Strings(buckets)
	for _, bucketID := range buckets {
		meta := setAsideByBucket[bucketID]
		p := sqlByID[bucketID]
		files, ferr := countStorageFiles(pluginhost.PluginSetAsideDir(dataBase, bucketID))
		if ferr != nil {
			addStoredErr(fmt.Sprintf("set-aside data files for %s could not be read: %v", bucketID, ferr))
		}
		models, merr := countStorageFiles(pluginhost.PluginSetAsideDir(modelsBase, bucketID))
		if merr != nil {
			addStoredErr(fmt.Sprintf("set-aside model files for %s could not be read: %v", bucketID, merr))
		}
		settingsCount := len(meta.sa.Settings)
		if p.Memories == 0 && p.Keys == 0 && files == 0 && models == 0 && settingsCount == 0 {
			continue
		}
		views = append(views, dashboard.PluginStoredView{
			ID:             bucketID,
			ForPlugin:      meta.forPlugin,
			PriorPublisher: meta.sa.PublisherID,
			Reason:         meta.sa.Reason,
			SetAside:       true,
			Memories:       p.Memories,
			Replaced:       p.Replaced,
			Keys:           p.Keys,
			Files:          files,
			Models:         models,
			Settings:       settingsCount,
		})
	}
	return views
}

func unidentifiedPluginDataErrors(dataBase string, scan pluginhost.PluginDataScan, knownLeaves map[string]bool) []string {
	var errs []string
	if len(scan.MarkerErrors) > 0 {
		errs = append(errs, fmt.Sprintf("unreadable or invalid plugin storage owner markers under %s: %s",
			filepath.Join(dataBase, ".by-id"), strings.Join(scan.MarkerErrors, "; ")))
	}
	var unknownDirs, unknownFiles int
	var unknownBytes int64
	for _, leaf := range scan.Leaves {
		if knownLeaves[leaf] {
			continue
		}
		f, b, uerr := pluginhost.PluginDataLeafUsage(dataBase, leaf)
		if uerr != nil {
			unknownDirs++
			errs = append(errs, fmt.Sprintf("unidentified plugin data directory %s could not be inspected: %v",
				filepath.Join(dataBase, ".by-id", leaf), uerr))
			continue
		}
		if f > 0 || b > 0 {
			unknownDirs++
			unknownFiles += f
			unknownBytes += b
		}
	}
	if unknownDirs > 0 {
		errs = append(errs, fmt.Sprintf("unidentified retained plugin data: %d directory(ies) (%d file(s), %d bytes) under %s could not be matched to a known plugin ID and cannot be removed here without guessing ownership; inspect or remove them by hand",
			unknownDirs, unknownFiles, unknownBytes, filepath.Join(dataBase, ".by-id")))
	}
	return errs
}

func (a *App) markStoredInstalled(views []dashboard.PluginStoredView, pending []dashboard.PluginPendingView) {
	active := a.installedReleases()
	phase := make(map[string]string, len(pending))
	for _, p := range pending {
		phase[p.ID] = p.Phase
	}
	for i := range views {
		if views[i].SetAside {
			continue
		}
		_, on := active[views[i].ID]
		views[i].Installed, views[i].Pending = on, phase[views[i].ID]
	}
}

func (a *App) PluginStoredPage(req dashboard.PluginStoredRequest) (*dashboard.PluginStoredPage, error) {
	if a.store == nil {
		return nil, errors.New("plugins: there is no identity database to read from yet")
	}
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	page := &dashboard.PluginStoredPage{Plugin: req.Plugin, Kind: req.Kind, Before: req.Before}
	switch req.Kind {
	case "memories":
		rows, total, next, err := a.store.PluginStoredMemories(req.Plugin, req.Before)
		if err != nil {
			return nil, fmt.Errorf("plugins: what %s remembered could not be read: %w", req.Plugin, err)
		}
		page.Total, page.Next = total, next
		for _, m := range rows {
			row := dashboard.PluginStoredMemory{ID: m.ID, Text: m.Text, StoredAt: stamp(m.CreatedAt), Temporary: m.Temp}
			if m.SupersededBy != "" {
				row.ReplacedBy, row.ReplacedAt = m.SupersededBy, stamp(m.UpdatedAt)
			}
			page.Memories = append(page.Memories, row)
		}
	case "keys":
		rows, total, next, err := a.store.PluginStoredKeys(req.Plugin, req.Before)
		if err != nil {
			return nil, fmt.Errorf("plugins: the keys %s stored could not be read: %w", req.Plugin, err)
		}
		page.Total, page.Next = total, next
		for _, k := range rows {
			page.Keys = append(page.Keys, dashboard.PluginStoredKey{Key: k.Key, Value: k.Value, StoredAt: stamp(k.UpdatedAt),
				Temporary: k.Temp, DeletionMarker: k.DeletionMarker})
		}
	default:
		return nil, fmt.Errorf("plugins: what a plugin stored is read as memories or keys, not %q", req.Kind)
	}
	return page, nil
}

func storedCounts(memories, replaced, keys int) string {
	count := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	said := count(memories, "memory", "memories")
	if replaced > 0 {
		said += fmt.Sprintf(" (%d of them replaced)", replaced)
	}
	return said + " and " + count(keys, "key", "keys")
}

func storedCountsAll(memories, replaced, keys, files, models, settings int) string {
	count := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	said := storedCounts(memories, replaced, keys)
	if files > 0 {
		said += ", " + count(files, "private file", "private files")
	}
	if models > 0 {
		said += ", " + count(models, "legacy model file", "legacy model files")
	}
	if settings > 0 {
		said += ", " + count(settings, "saved setting", "saved settings")
	}
	return said
}

func (a *App) RemovePluginStored(id string) error {
	if id == "" {
		return errors.New("plugins: name the plugin whose stored data is to be removed")
	}
	if a.store == nil {
		return errors.New("plugins: there is no identity database to remove from yet")
	}
	active := a.activePlugin(id) != nil
	dataBase, modelsBase := a.pluginStorageDirs()
	inv, invErr := a.collectLegacyInventory(a.lifetime(), id)
	if invErr != nil {
		return fmt.Errorf("plugins: legacy storage inventory for %s could not be read: %w", id, invErr)
	}

	var said string
	publishedCfg := false
	err := func() error {
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		book, err := a.loadOwnersBookLocked()
		if err != nil {
			return fmt.Errorf("plugins: ownership metadata for %s could not be read: %w", id, err)
		}
		if isSetAside, parentID, priorPub, setAsideSettings := findSetAsideBucket(book, id); isSetAside {
			said, err = a.removeSetAsideStoredLocked(book, id, parentID, priorPub, setAsideSettings, dataBase, modelsBase)
			return err
		}
		said, publishedCfg, err = a.removeOrdinaryStoredLocked(book, id, active, dataBase, modelsBase, inv)
		return err
	}()
	if err != nil {
		if publishedCfg {
			a.profileChanged()
		}
		return err
	}
	a.storedRemoved.Store(&said)
	logsink.Info("catalog.end", "%s", said)
	if publishedCfg {
		a.profileChanged()
	} else {
		a.pluginsChanged()
	}
	return nil
}

func findSetAsideBucket(book *store.PluginOwnersBook, id string) (isSetAside bool, parentID, priorPub string, setAsideSettings int) {
	isSetAside = strings.Contains(id, "@setaside-")
	if book == nil {
		return isSetAside, "", "", 0
	}
	for pid, rec := range book.Plugins {
		if rec == nil {
			continue
		}
		for _, sa := range rec.SetAside {
			if sa.BucketID == id {
				return true, pid, sa.PublisherID, len(sa.Settings)
			}
		}
		if rec.PendingSetAside != nil && rec.PendingSetAside.BucketID == id {
			return true, pid, rec.PendingSetAside.PublisherID, len(rec.PendingSetAside.Settings)
		}
	}
	return isSetAside, "", "", 0
}

func (a *App) removeSetAsideStoredLocked(book *store.PluginOwnersBook, id, parentID, priorPub string, setAsideSettings int, dataBase, modelsBase string) (string, error) {
	if parentID == "" {
		parentID, _, _ = strings.Cut(id, "@setaside-")
	}
	if err := pluginhost.CheckManagedStorageRoot(dataBase, ".setaside"); err != nil {
		return "", fmt.Errorf("plugins: set-aside private files for %s: %w", parentID, err)
	}
	if err := pluginhost.CheckManagedStorageRoot(modelsBase, ".setaside"); err != nil {
		return "", fmt.Errorf("plugins: set-aside legacy models for %s: %w", parentID, err)
	}
	removed, err := a.store.RemovePluginStored(id)
	if err != nil {
		return "", fmt.Errorf("plugins: what %s stored was not removed: %w", id, err)
	}
	removedFiles, ferr := removeSetAsideDir(dataBase, id)
	if ferr != nil {
		return "", fmt.Errorf("plugins: set-aside private files for %s were not removed: %w", parentID, ferr)
	}
	removedModels, merr := removeSetAsideDir(modelsBase, id)
	if merr != nil {
		return "", fmt.Errorf("plugins: set-aside legacy models for %s were not removed: %w", parentID, merr)
	}
	if book != nil && book.Plugins != nil {
		if rec := book.Plugins[parentID]; rec != nil {
			kept := rec.SetAside[:0]
			for _, sa := range rec.SetAside {
				if sa.BucketID != id {
					kept = append(kept, sa)
				}
			}
			if len(kept) == 0 {
				rec.SetAside = nil
			} else {
				rec.SetAside = kept
			}
			if rec.PendingSetAside != nil && rec.PendingSetAside.BucketID == id {
				rec.PendingSetAside = nil
			}
			if ownerRecordEmpty(rec) {
				delete(book.Plugins, parentID)
			}
			if serr := a.saveOwnersBookLocked(book); serr != nil {
				return "", fmt.Errorf("plugins: set-aside metadata for %s was not cleared: %w", parentID, serr)
			}
		}
	}
	total := removed.Memories + removed.Keys + removedFiles + removedModels + setAsideSettings
	if total == 0 {
		return fmt.Sprintf("%s had nothing set aside; nothing was removed.", parentID), nil
	}
	return fmt.Sprintf("Removed set-aside data of %s (earlier publisher %s): %s.",
		parentID, priorPublisherLabel(priorPub),
		storedCountsAll(removed.Memories, removed.Replaced, removed.Keys, removedFiles, removedModels, setAsideSettings)), nil
}

func (a *App) removeOrdinaryStoredLocked(book *store.PluginOwnersBook, id string, active bool, dataBase, modelsBase string, inv legacyInventory) (string, bool, error) {
	stateClaimants := a.stateClaimantIDs(book)
	dataLegacyStatus, lerr := a.resolveLegacyOwnership(dataBase, id, inv, stateClaimants)
	if lerr != nil {
		return "", false, fmt.Errorf("plugins: %s legacy private directory: %w", id, lerr)
	}
	modelsLegacyStatus, lerr := a.resolveLegacyOwnership(modelsBase, id, inv, stateClaimants)
	if lerr != nil {
		return "", false, fmt.Errorf("plugins: %s legacy model directory: %w", id, lerr)
	}
	dataLegacyOwned := dataLegacyStatus == pluginhost.LegacyDirOwned
	modelsLegacyOwned := modelsLegacyStatus == pluginhost.LegacyDirOwned
	if dataBase != "" {
		if err := pluginhost.CheckManagedStorageRoot(dataBase, ".by-id"); err != nil {
			return "", false, fmt.Errorf("plugins: private directory of %s cannot be cleared: %w", id, err)
		}
		if active {
			if cerr := pluginhost.CheckContainedStorageDir(dataBase, pluginhost.PluginStorageDir(dataBase, id)); cerr != nil {
				return "", false, fmt.Errorf("plugins: private directory of %s cannot be cleared while linked externally: %w", id, cerr)
			}
		}
	}
	if modelsBase != "" {
		if err := pluginhost.CheckManagedStorageRoot(modelsBase, ".by-id"); err != nil {
			return "", false, fmt.Errorf("plugins: legacy models directory of %s cannot be cleared: %w", id, err)
		}
	}

	removed, err := a.store.RemovePluginStored(id)
	if err != nil {
		return "", false, fmt.Errorf("plugins: what %s stored was not removed: %w", id, err)
	}
	removedFiles, ferr := removePluginDirAndCompat(dataBase, id, active, dataLegacyOwned)
	if ferr != nil {
		return "", false, fmt.Errorf("plugins: private files of %s were not removed: %w", id, ferr)
	}
	removedModels, merr := removePluginDirAndCompat(modelsBase, id, false, modelsLegacyOwned)
	if merr != nil {
		return "", false, fmt.Errorf("plugins: legacy models of %s were not removed: %w", id, merr)
	}
	publishedCfg := false
	removedSettings := 0
	if !active {
		if a.hasConfig() {
			removedSettings = len(a.configSnapshot().Plugins.Settings[id])
		}
		if removedSettings > 0 {
			var serr error
			publishedCfg, serr = a.clearAllPluginSettingsNoBroadcast(id)
			if serr != nil {
				return "", publishedCfg, fmt.Errorf("plugins: saved settings of %s were not removed: %w", id, serr)
			}
		}
		if book != nil {
			dirty := false
			if clearUpgradeEligibility(book, id) {
				dirty = true
			}
			if rec := book.Plugins[id]; rec != nil && (rec.DataPublisher != "" || rec.DataPlatform || rec.DataPackageHash != "" || rec.Unowned) {
				rec.DataPublisher = ""
				rec.DataPlatform = false
				rec.DataPackageHash = ""
				rec.Unowned = false
				if ownerRecordEmpty(rec) {
					delete(book.Plugins, id)
				}
				dirty = true
			}
			if dirty {
				if serr := a.saveOwnersBookLocked(book); serr != nil {
					return "", publishedCfg, fmt.Errorf("plugins: owner record of %s was not cleared: %w", id, serr)
				}
			}
		}
	}
	if removedFiles == 0 && removedModels == 0 && removedSettings == 0 {
		if removed.Memories == 0 && removed.Keys == 0 {
			return fmt.Sprintf("%s had nothing stored in this identity's database; nothing was removed.", id), publishedCfg, nil
		}
		return fmt.Sprintf("Removed what %s stored in this identity's database: %s.",
			id, storedCounts(removed.Memories, removed.Replaced, removed.Keys)), publishedCfg, nil
	}
	return fmt.Sprintf("Removed what %s stored here: %s.",
		id, storedCountsAll(removed.Memories, removed.Replaced, removed.Keys, removedFiles, removedModels, removedSettings)), publishedCfg, nil
}

func (a *App) RemovePluginData(id string) error {
	return a.removePluginDataScoped(id, false)
}

func (a *App) RemovePluginDataMarker(id string) error {
	return a.removePluginDataScoped(id, true)
}

func (a *App) removePluginDataScoped(id string, markerOnly bool) error {
	if !plainName(id) {
		return fmt.Errorf("plugins: refusing to remove data files for %q — not a plain plugin id", id)
	}
	if _, safe := a.SafeMode(); safe {
		return errors.New("plugins: plugin data files cannot be removed in SAFE mode")
	}
	if a.store != nil {
		if _, frozen := a.store.Frozen(); frozen {
			return errors.New("plugins: plugin data files cannot be removed in SAFE mode")
		}
	}
	a.installMu.Lock()
	defer a.installMu.Unlock()
	if _, active := a.installedReleases()[id]; active {
		return fmt.Errorf("plugins: uninstall %s before removing its data files", id)
	}
	for _, p := range a.pluginPendingViews() {
		if p.ID == id {
			return fmt.Errorf("plugins: %s is still %s — uninstall it before removing its data files", id, p.Phase)
		}
	}
	if _, err := os.Stat(filepath.Join("plugins", id)); err == nil {
		return fmt.Errorf("plugins: uninstall %s before removing its data files", id)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("plugins: could not check whether %s is installed: %w", id, err)
	}
	c := a.configSnapshot()
	dataBase := a.pluginDataBaseDir(&c)
	if dataBase == "" {
		return errors.New("plugins: there is no identity data directory configured")
	}
	removeFn := pluginhost.RemovePluginData
	if markerOnly {
		removeFn = pluginhost.RemovePluginDataMarkerOnly
	} else if a.removePluginData != nil {
		removeFn = a.removePluginData
	}
	res, err := removeFn(a.lifetime(), dataBase, id)
	fileWord := func(n int) string {
		if n == 1 {
			return "file"
		}
		return "files"
	}
	if err != nil {
		if res.SyncFailed {
			target := res.SyncTarget
			if target == nil {
				if captured, cerr := pluginhost.PluginDataSyncTargetFor(dataBase); cerr == nil {
					target = captured
				}
			}
			a.recordPendingDataSync(dataBase, target)
		}
		if res.PartialDataRemoval || res.DataRemoved || res.MarkerRemoved || res.SyncFailed {
			var said string
			switch {
			case res.PartialDataRemoval:
				if res.Files > 0 || res.Bytes > 0 || res.RemainingFiles > 0 || res.RemainingBytes > 0 {
					said = fmt.Sprintf("Removal of %s's private data files was incomplete (removed %d %s, %d bytes; %d %s, %d bytes remain): %v",
						id, res.Files, fileWord(res.Files), res.Bytes, res.RemainingFiles, fileWord(res.RemainingFiles), res.RemainingBytes, err)
				} else {
					said = fmt.Sprintf("Removal of %s's private data files was incomplete (some files may already be gone): %v", id, err)
				}
			case res.DataRemoved:
				said = fmt.Sprintf("Removed %s's private data files (%d %s, %d bytes), but remaining cleanup did not finish: %v",
					id, res.Files, fileWord(res.Files), res.Bytes, err)
			case res.MarkerRemoved:
				said = fmt.Sprintf("Removed %s's remaining plugin data owner marker under plugins-data, but directory sync failed: %v", id, err)
			default:
				said = fmt.Sprintf("Plugin data directory durability sync for %s failed: %v", id, err)
			}
			a.storedRemoved.Store(&said)
			logsink.Warn("catalog.end", "%s", said)
			a.pluginsChanged()
			return fmt.Errorf("plugins: %s", said)
		}
		a.pluginsChanged()
		return fmt.Errorf("plugins: %s's data files were not removed: %w", id, err)
	}
	if res.Synced {
		a.clearPendingDataSync(dataBase, res.SyncTarget)
	}
	var said string
	switch {
	case res.DataRemoved && (res.Files > 0 || res.Bytes > 0):
		said = fmt.Sprintf("Removed %s's private data files (%d %s, %d bytes). Host receipts and machine-shared models are kept.", id, res.Files, fileWord(res.Files), res.Bytes)
	case res.DataRemoved:
		said = fmt.Sprintf("Removed %s's empty private data directory under plugins-data. Host receipts and machine-shared models are kept.", id)
	case res.MarkerRemoved:
		said = fmt.Sprintf("Removed %s's remaining plugin data owner marker under plugins-data; its private data files were already gone.", id)
	default:
		said = fmt.Sprintf("%s had no data files under plugins-data; nothing was removed.", id)
	}
	a.storedRemoved.Store(&said)
	logsink.Info("catalog.end", "%s", said)
	a.pluginsChanged()
	return nil
}

type pendingDataSync struct {
	base   string
	target *pluginhost.PluginDataSyncTarget
}

func (a *App) hasPendingDataSync() bool {
	a.dataSyncMu.Lock()
	defer a.dataSyncMu.Unlock()
	return len(a.pendingDataSyncs) > 0
}

func (a *App) pendingDataSyncList() []pendingDataSync {
	a.dataSyncMu.Lock()
	defer a.dataSyncMu.Unlock()
	out := make([]pendingDataSync, len(a.pendingDataSyncs))
	copy(out, a.pendingDataSyncs)
	return out
}

func (a *App) recordPendingDataSync(base string, target *pluginhost.PluginDataSyncTarget) {
	cleanBase := filepath.Clean(base)
	a.dataSyncMu.Lock()
	defer a.dataSyncMu.Unlock()
	for _, existing := range a.pendingDataSyncs {
		if target != nil && existing.target != nil && existing.target.SameAs(target) {
			return
		}
		if target == nil && existing.target == nil && filepath.Clean(existing.base) == cleanBase {
			return
		}
	}
	a.pendingDataSyncs = append(a.pendingDataSyncs, pendingDataSync{base: cleanBase, target: target})
}

func (a *App) clearPendingDataSync(base string, target *pluginhost.PluginDataSyncTarget) {
	cleanBase := filepath.Clean(base)
	a.dataSyncMu.Lock()
	defer a.dataSyncMu.Unlock()
	kept := a.pendingDataSyncs[:0]
	for _, entry := range a.pendingDataSyncs {
		matched := false
		if entry.target != nil {
			matched = target != nil && entry.target.SameAs(target)
		} else {
			matched = filepath.Clean(entry.base) == cleanBase
		}
		if !matched {
			kept = append(kept, entry)
		}
	}
	a.pendingDataSyncs = kept
}

func (a *App) SyncPluginDataDir() error {
	if _, safe := a.SafeMode(); safe {
		return errors.New("plugins: plugin data directory cannot be synced in SAFE mode")
	}
	if a.store != nil {
		if _, frozen := a.store.Frozen(); frozen {
			return errors.New("plugins: plugin data directory cannot be synced in SAFE mode")
		}
	}
	a.installMu.Lock()
	defer a.installMu.Unlock()
	pending := a.pendingDataSyncList()
	if len(pending) == 0 {
		a.pluginsChanged()
		return nil
	}
	var firstErr error
	for _, entry := range pending {
		var err error
		if a.syncPluginDataDir != nil && entry.target == nil {
			err = a.syncPluginDataDir(entry.base)
		} else {
			err = pluginhost.SyncPluginDataDirForTarget(entry.base, entry.target)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		a.clearPendingDataSync(entry.base, entry.target)
	}
	if firstErr != nil || a.hasPendingDataSync() {
		if firstErr == nil {
			firstErr = errors.New("pending plugins-data durability sync remains unresolved")
		}
		said := fmt.Sprintf("Plugin data directory durability sync failed: %v", firstErr)
		a.storedRemoved.Store(&said)
		logsink.Warn("catalog.end", "%s", said)
		a.pluginsChanged()
		return fmt.Errorf("plugins: %s", said)
	}
	said := "Synced the plugins-data directory to disk."
	a.storedRemoved.Store(&said)
	logsink.Info("catalog.end", "%s", said)
	a.pluginsChanged()
	return nil
}

func countUpdates(views []dashboard.CatalogEntryView) int {
	n := 0
	for _, v := range views {
		if v.UpdateAvailable {
			n++
		}
	}
	return n
}

func (a *App) catalogUpdateCount() int { return countUpdates(a.catalogViews()) }

type installedRelease struct{ version, tier, needs, pkgPath, archiveSHA256 string }

func (a *App) installedReleases() map[string]installedRelease {
	a.pluginMu.Lock()
	defer a.pluginMu.Unlock()
	out := make(map[string]installedRelease, len(a.plugins)+len(a.activeMeta))
	for _, p := range a.plugins {
		rel := installedRelease{version: p.Version, tier: p.Tier.String()}
		if meta, ok := a.activeMeta[p.ID]; ok {
			rel.pkgPath = meta.pkg
			if meta.owner != nil {
				if meta.owner.Package != "" {
					rel.pkgPath = meta.owner.Package
				}
				rel.archiveSHA256 = meta.owner.ArchiveSHA256
			}
		}
		out[p.ID] = rel
	}
	for _, act := range a.assetActivationsLocked() {
		out[act.ID] = installedRelease{
			version:       act.Version,
			tier:          act.Asset.Tier.String(),
			pkgPath:       act.Package,
			archiveSHA256: act.ArchiveSHA256,
		}
	}
	return out
}

func (a *App) assetActivationsLocked() []*pluginhost.Activation {
	var out []*pluginhost.Activation
	for _, m := range a.activeMeta {
		if act := m.owner; act != nil && act.Plugin == nil && act.Asset != nil {
			out = append(out, act)
		}
	}
	return out
}

func (a *App) catalogViews() []dashboard.CatalogEntryView {
	if a.catalog.Current() == nil {
		return nil
	}
	return a.catalogViewsFrom(a.pluginPendingViews())
}

func (a *App) catalogViewsFrom(pendingViews []dashboard.PluginPendingView) []dashboard.CatalogEntryView {
	cat := a.catalog.Current()
	if cat == nil {
		return nil
	}
	needs := map[string]string{}
	instances := a.pluginFacility().Snapshot().Instances
	for _, v := range instances {
		if s := latestSelection(v); s != nil {
			needs[v.ID] = s.Needs
		}
	}
	installed := a.installedReleases()
	for id, ir := range installed {
		ir.needs = needs[id]
		installed[id] = ir
	}
	pending := a.pendingSummariesFrom(pendingViews)

	for id, mark := range a.safeBootHeld() {
		if _, known := pending[id]; !known {
			if _, runs := installed[id]; !runs {
				pending[id] = mark
			}
		}
	}
	views := catalogViewsFor(cat, installed, pending)

	if a.engine != nil {
		for id, r := range a.updateRemakes(a.engine.Instruments(), pending, newestBasis(instances)) {
			for i := range views {
				if views[i].ID == id {
					views[i].Remakes, views[i].RemakeSeconds = r.vectors, int64(r.about/time.Second)
				}
			}
		}
	}
	return views
}

func markPendingUpdates(pending []dashboard.PluginPendingView, views []dashboard.CatalogEntryView) {
	if len(pending) == 0 || len(views) == 0 {
		return
	}
	byID := make(map[string]dashboard.CatalogEntryView, len(views))
	for _, v := range views {
		byID[v.ID] = v
	}
	for i := range pending {
		if pending[i].Phase != lifeRefused || pending[i].ManualRecovery {
			continue
		}
		ce, ok := byID[pending[i].ID]
		if !ok || !ce.UpdateAvailable {
			continue
		}
		pending[i].UpdateVersion = ce.Version
		pending[i].UpdateBuild = ce.Build
		pending[i].TargetSHA256 = ce.TargetSHA256
		if pending[i].FromSHA256 == "" {
			pending[i].FromSHA256 = ce.FromSHA256
		}
	}
}

func catalogViewsFor(cat *plugincatalog.Index, installed map[string]installedRelease, pending map[string]pendingMark) []dashboard.CatalogEntryView {
	out := make([]dashboard.CatalogEntryView, 0, len(cat.Plugins))
	for _, e := range cat.Plugins {
		_, pkg, _ := cat.Select(e.ID)
		v := dashboard.CatalogEntryView{ID: e.ID, Version: e.Version, Tier: e.Tier, Summary: e.Summary, Available: pkg != nil,
			Description: e.Description, Publisher: e.Publisher, Homepage: e.Homepage, License: e.License,
			Title: e.Title, Category: e.Category, Keywords: e.Keywords, Updated: e.Updated}
		if pkg != nil {
			v.Size = pkg.Size
			v.TargetSHA256 = pkg.SHA256

			v.Build = "system"
			if pkg.Portable() {
				v.Build = "portable"
			}
		}

		if ok, why := e.SupportedBy(version.Authored()); !ok {
			v.Available, v.Requires, v.TargetSHA256 = false, why, ""
		} else if pkg != nil {
			if ok, why := pkg.RunsOn(systemVersion()); !ok {
				v.Available, v.Requires, v.TargetSHA256 = false, why, ""
			}
		}
		if ir, ok := installed[e.ID]; ok {
			v.Installed, v.Needs = true, ir.needs
			v.InstalledVersion, v.InstalledTier = ir.version, ir.tier
			v.UpdateAvailable = v.Available && plugincatalog.NewerVersion(e.Version, ir.version)
		}

		if pm, ok := pending[e.ID]; ok {
			v.Pending, v.PendingText = pm.phase, pm.text
			if pm.needs != "" {
				v.Needs = pm.needs
			}
			if pm.phase == lifeUnstarted {
				v.StartVersion, v.StartSHA256 = pm.version, pm.startSHA256
			}
			if pm.manualRecov {
				v.PackageDir, v.ManualRecovery = pm.packageDir, true
			} else if !v.Installed && pm.phase == lifeRefused && v.Available && isValidArchiveSHA256(pm.fromSHA256) && isValidArchiveSHA256(v.TargetSHA256) && pm.version != "" && plugincatalog.NewerVersion(e.Version, pm.version) {
				v.UpdateAvailable = true
				v.FromSHA256 = pm.fromSHA256
			}
		}
		out = append(out, v)
	}
	return out
}

type CatalogInstallRefusal struct {
	ID      string
	Reason  string
	Cause   error
	Cleanup error
}

func (r *CatalogInstallRefusal) Error() string {

	var s string
	if r.Reason == "stale_slot" {
		s = fmt.Sprintf("plugins: %s: %v. Nothing was changed by this attempt; reload the page to see what the slot holds", r.ID, r.Cause)
	} else {
		s = fmt.Sprintf("plugins: %s not installed: %v", r.ID, r.Cause)
	}
	if r.Cleanup != nil {
		s += "; AND what the attempt made could not be removed: " + r.Cleanup.Error()
	}
	return s
}

func (r *CatalogInstallRefusal) Unwrap() error { return r.Cause }

const reservedIDRefusal = "%q begins with %q, a word the host uses for its own parts: a plugin's words reach the identity marked \"plugin <id> says\", and under this id they would read as the host speaking. A new plugin is not installed under it; one already installed under such an id keeps working"

func slotPackageFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".aiiospkg") {
			pkgs = append(pkgs, filepath.Join(dir, e.Name()))
		}
	}
	return pkgs, nil
}

func slotHoldsPackage(slot string) bool {
	m, err := slotPackageFiles(slot)
	return err == nil && len(m) > 0
}

func plainName(s string) bool {
	return s != "" && s != "." && !strings.ContainsAny(s, "/\\") && !strings.Contains(s, "..")
}

func archiveSHA256(path string) (string, error) {
	f, _, err := openRegularPackageFile(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func singleSlotArchiveSHA256(slot string) (string, error) {
	matches, err := slotPackageFiles(slot)
	if err != nil {
		return "", err
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("expected one package in %s, found %d", slot, len(matches))
	}
	return archiveSHA256(matches[0])
}

func activeSlotArchiveSHA256Locked(slot string) (string, error) {
	matches, err := slotPackageFiles(slot)
	if err != nil {
		return "", err
	}
	if len(matches) == 1 {
		return archiveSHA256(matches[0])
	}
	if len(matches) == 2 {
		rec, exists, rerr := readHeldMark(slot)
		if rerr == nil && exists {
			if _, _, matched, merr := matchInterruptedHeldPair(rec, matches); merr == nil && matched {
				return rec.SHA256, nil
			}
		}
	}
	return "", fmt.Errorf("expected one package in %s, found %d", slot, len(matches))
}

func sameSlotPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	aa, ea := filepath.Abs(ca)
	ab, eb := filepath.Abs(cb)
	return ea == nil && eb == nil && aa == ab
}

func isCustomPluginSlot(id, dir, pkg string) (string, bool) {
	actual := dir
	if actual == "" && pkg != "" {
		actual = filepath.Dir(pkg)
	}
	if actual == "" || !plainName(id) {
		return "", false
	}
	if !sameSlotPath(filepath.Dir(actual), "plugins") {
		return "", false
	}
	if !sameSlotPath(actual, filepath.Join("plugins", id)) {
		return actual, true
	}
	return "", false
}

func displaySlotPath(dir string) string {
	if rel, err := filepath.Rel(".", dir); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return dir
}

type siblingStatMemo struct {
	stamp      fileStamp
	roots      packagefmt.TrustRoots
	verifiedAt time.Time
	rawSHA256  string
	verifiedID string
}

type checkedSibling struct {
	stamp         fileStamp
	roots         packagefmt.TrustRoots
	verifiedAt    time.Time
	rawSHA256     string
	verifiedID    string
	bytesVerified bool
}

type pendingSibling struct {
	dir       string
	path      string
	roots     packagefmt.TrustRoots
	wantStamp fileStamp
	hasMemo   bool
	memo      siblingStatMemo
}

type siblingReadFailure struct {
	r   io.Reader
	err error
}

func (f *siblingReadFailure) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err != nil && err != io.EOF && f.err == nil {
		f.err = err
	}
	return n, err
}

func (a *App) siblingNow() time.Time {
	if a.siblingNowFn != nil {
		return a.siblingNowFn()
	}
	return time.Now()
}

func (a *App) siblingSleep(d time.Duration) {
	if a.siblingSleepFn != nil {
		a.siblingSleepFn(d)
		return
	}
	time.Sleep(d)
}

func (a *App) siblingFileStampOpen(f *os.File, info fs.FileInfo) fileStamp {
	base := fileStampFromOpenFile(f, info)
	if a.siblingStampFn != nil {
		return a.siblingStampFn(info, base)
	}
	return base
}

func (a *App) statSiblingFile(path string) (fileStamp, bool, error) {
	stamp, regular, err := statSiblingPath(path)
	if err != nil || !regular {
		return stamp, regular, err
	}
	if a.siblingStampFn != nil {
		st, serr := os.Stat(path)
		if serr != nil {
			return fileStamp{}, false, serr
		}
		return a.siblingStampFn(st, stamp), true, nil
	}
	return stamp, true, nil
}

func (a *App) pluginTrustRoots() packagefmt.TrustRoots {
	if opts := a.pluginOptions(); opts != nil {
		return opts.Roots
	}
	return packagefmt.TrustRoots{}
}

func (a *App) getSiblingMemo(path string) (siblingStatMemo, bool) {
	a.siblingVerifyMu.Lock()
	defer a.siblingVerifyMu.Unlock()
	m, ok := a.siblingVerifyCache[path]
	return m, ok
}

func (a *App) storeSiblingMemo(path string, m siblingStatMemo) {
	a.siblingVerifyMu.Lock()
	defer a.siblingVerifyMu.Unlock()
	if a.siblingVerifyCache == nil {
		a.siblingVerifyCache = map[string]siblingStatMemo{}
	}
	a.siblingVerifyCache[path] = m
}

func (a *App) deleteSiblingMemo(path string) {
	a.siblingVerifyMu.Lock()
	defer a.siblingVerifyMu.Unlock()
	delete(a.siblingVerifyCache, path)
}

func (a *App) pruneSiblingMemos(canonical string, seenPaths map[string]bool) {
	a.siblingVerifyMu.Lock()
	defer a.siblingVerifyMu.Unlock()
	for k := range a.siblingVerifyCache {
		if !seenPaths[k] && !sameSlotPath(filepath.Dir(k), canonical) {
			delete(a.siblingVerifyCache, k)
		}
	}
}

func (a *App) hashRegularSibling(path string) (rawSHA string, stamp fileStamp, stable bool, err error) {
	f, infoBefore, err := openRegularPackageFile(path)
	if err != nil {
		return "", fileStamp{}, false, err
	}
	defer f.Close()
	stampBefore := a.siblingFileStampOpen(f, infoBefore)
	if a.afterSiblingHashOpen != nil {
		a.afterSiblingHashOpen(path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fileStamp{}, false, err
	}
	infoAfter, serr := f.Stat()
	if serr != nil {
		return "", fileStamp{}, false, serr
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), stampBefore, a.siblingFileStampOpen(f, infoAfter) == stampBefore, nil
}

func (a *App) settleSiblingBeforeRead(path string) (settledAt time.Time, settled bool, err error) {
	stamp, regular, sterr := a.statSiblingFile(path)
	if sterr != nil {
		if errors.Is(sterr, fs.ErrNotExist) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, sterr
	}
	if !regular {
		return time.Time{}, false, nil
	}
	if !stamp.hasIdentity {
		return time.Time{}, false, fmt.Errorf("cannot establish platform-supported file identity for sibling %s", path)
	}
	now := a.siblingNow()
	if stamp.ctimeGran <= 0 {

		wait, ok := stamp.unknownGranSettleWait(now)
		if !ok {
			return time.Time{}, false, fmt.Errorf("sibling file change timestamp cannot be safely bounded for %s", path)
		}
		if wait > 0 {
			if a.beforeSiblingCtimeWait != nil {
				a.beforeSiblingCtimeWait(path)
			}
			a.siblingSleep(wait)
			now = a.siblingNow()
			if !stamp.settledForReadAt(now) {
				return time.Time{}, false, fmt.Errorf("sibling file change timestamp cannot be safely bounded for %s", path)
			}
		}
		return now, true, nil
	}
	if !stamp.ctimeSafeAt(now) {
		wait, ok := stamp.ctimeSafeWait(now)
		if !ok {
			return time.Time{}, false, fmt.Errorf("sibling file change timestamp cannot be safely bounded for %s", path)
		}
		if a.beforeSiblingCtimeWait != nil {
			a.beforeSiblingCtimeWait(path)
		}
		a.siblingSleep(wait)
		now = a.siblingNow()
	}
	return now, true, nil
}

func (a *App) checkObservedCustomSlot(id, dir, pkg string) (string, error) {
	actual, custom := isCustomPluginSlot(id, dir, pkg)
	if !custom {
		return "", nil
	}
	if pkg != "" {
		if _, err := os.Stat(pkg); err == nil {
			return displaySlotPath(actual), nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	pkgs, err := slotPackageFiles(actual)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	if len(pkgs) > 0 {
		return displaySlotPath(actual), nil
	}
	return "", nil
}

func (a *App) inspectCustomSlots(id string, checked map[string]checkedSibling) (customDir string, pending []pendingSibling, err error) {
	f := a.pluginFacility()
	for _, v := range f.Snapshot().Instances {
		if v.ID == id {
			found, cerr := a.checkObservedCustomSlot(id, v.Dir, v.Package)
			if cerr != nil || found != "" {
				return found, nil, cerr
			}
		}
	}
	for _, sk := range f.Skips() {
		if sk.ID == id {
			found, cerr := a.checkObservedCustomSlot(id, sk.Dir, sk.Package)
			if cerr != nil || found != "" {
				return found, nil, cerr
			}
		}
	}
	a.pluginMu.Lock()
	var lifeDir, lifePkg string
	if l, ok := a.pluginLife[id]; ok {
		lifeDir, lifePkg = l.view.Dir, l.view.Package
	}
	a.pluginMu.Unlock()
	if found, cerr := a.checkObservedCustomSlot(id, lifeDir, lifePkg); cerr != nil || found != "" {
		return found, nil, cerr
	}
	if !plainName(id) {
		return "", nil, nil
	}
	dirs, derr := pluginSlotDirs()
	if derr != nil {
		return "", nil, derr
	}
	canonical := filepath.Join("plugins", id)
	roots := a.pluginTrustRoots()
	seenPaths := map[string]bool{}
	for _, pdir := range dirs {
		if sameSlotPath(pdir, canonical) {
			continue
		}
		pkgs, perr := slotPackageFiles(pdir)
		if errors.Is(perr, fs.ErrNotExist) {
			continue
		}
		if perr != nil {
			return "", nil, perr
		}
		for _, pkgPath := range pkgs {
			stamp, regular, sterr := a.statSiblingFile(pkgPath)
			if errors.Is(sterr, fs.ErrNotExist) {
				a.deleteSiblingMemo(pkgPath)
				delete(checked, pkgPath)
				continue
			}
			if sterr != nil {
				return "", nil, sterr
			}
			if !regular {

				a.deleteSiblingMemo(pkgPath)
				delete(checked, pkgPath)
				continue
			}
			if !stamp.hasIdentity {

				a.deleteSiblingMemo(pkgPath)
				delete(checked, pkgPath)
				return "", nil, fmt.Errorf("cannot establish platform-supported file identity for sibling %s", displaySlotPath(pdir))
			}
			seenPaths[pkgPath] = true
			memo, hasMemo := a.getSiblingMemo(pkgPath)
			if hasMemo && memo.roots == roots && memo.stamp == stamp && memo.stamp.ctimeSafeAt(memo.verifiedAt) {
				if memo.verifiedID == id {
					return displaySlotPath(pdir), nil, nil
				}
				continue
			}
			if c, ok := checked[pkgPath]; ok && c.roots == roots && c.stamp == stamp && (c.stamp.ctimeSafeAt(c.verifiedAt) || (c.stamp.ctimeGran == 0 && c.bytesVerified)) {
				if c.verifiedID == id {
					return displaySlotPath(pdir), nil, nil
				}
				continue
			}
			p := pendingSibling{
				dir:       pdir,
				path:      pkgPath,
				roots:     roots,
				wantStamp: stamp,
			}
			if hasMemo && memo.roots == roots && memo.stamp == stamp && memo.rawSHA256 != "" {
				p.hasMemo = true
				p.memo = memo
			} else if hasMemo {
				a.deleteSiblingMemo(pkgPath)
			}
			pending = append(pending, p)
		}
	}
	a.pruneSiblingMemos(canonical, seenPaths)
	return "", pending, nil
}

func (a *App) resolvePendingSiblings(pending []pendingSibling, checked map[string]checkedSibling) error {
	for _, p := range pending {
		if err := a.resolveOnePendingSibling(p, checked); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) resolveOnePendingSibling(p pendingSibling, checked map[string]checkedSibling) error {
	if p.hasMemo {
		tVerifyStart, settled, serr := a.settleSiblingBeforeRead(p.path)
		if serr != nil {
			a.deleteSiblingMemo(p.path)
			delete(checked, p.path)
			return serr
		}
		if !settled {
			a.deleteSiblingMemo(p.path)
			delete(checked, p.path)
			return nil
		}
		rawSHA, openStamp, stable, herr := a.hashRegularSibling(p.path)
		if herr != nil {
			a.deleteSiblingMemo(p.path)
			delete(checked, p.path)
			if errors.Is(herr, fs.ErrNotExist) || errors.Is(herr, errNotRegularPackage) {
				return nil
			}
			return herr
		}
		curStamp, regular, cerr := a.statSiblingFile(p.path)
		if cerr != nil {
			a.deleteSiblingMemo(p.path)
			delete(checked, p.path)
			if errors.Is(cerr, fs.ErrNotExist) {
				return nil
			}
			return cerr
		}
		if !regular {
			a.deleteSiblingMemo(p.path)
			delete(checked, p.path)
			return nil
		}
		if !stable || openStamp != p.wantStamp || curStamp != openStamp || !openStamp.settledForReadAt(tVerifyStart) {

			a.deleteSiblingMemo(p.path)
			delete(checked, p.path)
			return nil
		}
		if rawSHA == p.memo.rawSHA256 {
			p.memo.verifiedAt = tVerifyStart
			a.storeSiblingMemo(p.path, p.memo)
			checked[p.path] = checkedSibling{
				stamp:         openStamp,
				roots:         p.roots,
				verifiedAt:    tVerifyStart,
				rawSHA256:     rawSHA,
				verifiedID:    p.memo.verifiedID,
				bytesVerified: true,
			}
			if a.afterSiblingResolve != nil {
				a.afterSiblingResolve(p.path)
			}
			return nil
		}
		a.deleteSiblingMemo(p.path)
		delete(checked, p.path)
	}
	return a.verifyOneSibling(p, checked)
}

func (a *App) verifyOneSibling(c pendingSibling, checked map[string]checkedSibling) error {
	if a.verifySiblingFile != nil {
		return a.verifyOneSiblingWithHook(c, checked)
	}
	tVerifyStart, settled, serr := a.settleSiblingBeforeRead(c.path)
	if serr != nil {
		a.deleteSiblingMemo(c.path)
		delete(checked, c.path)
		return serr
	}
	if !settled {
		a.deleteSiblingMemo(c.path)
		delete(checked, c.path)
		return nil
	}
	f, infoBefore, err := openRegularPackageFile(c.path)
	if err != nil {
		a.deleteSiblingMemo(c.path)
		delete(checked, c.path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotRegularPackage) {
			return nil
		}
		return err
	}
	defer f.Close()
	stampBefore := a.siblingFileStampOpen(f, infoBefore)
	if !stampBefore.hasIdentity {
		return fmt.Errorf("cannot establish platform-supported file identity for sibling %s", c.path)
	}
	if !stampBefore.settledForReadAt(tVerifyStart) {
		return nil
	}
	rr := &siblingReadFailure{r: f}
	h := sha256.New()
	res, verr := packagefmt.Verify(io.TeeReader(rr, h), c.roots)
	if rr.err != nil {
		return rr.err
	}
	var verifiedID, rawSHA string
	if verr != nil {
		var pkgErr *packagefmt.Error
		if !errors.As(verr, &pkgErr) {
			return verr
		}

		if stampBefore.size <= maxCatalogPackageBytes {
			n, derr := io.Copy(h, io.LimitReader(rr, maxCatalogPackageBytes+1))
			if rr.err != nil {
				return rr.err
			}
			if derr != nil {
				return derr
			}
			if n <= maxCatalogPackageBytes {
				rawSHA = "sha256:" + hex.EncodeToString(h.Sum(nil))
			}
		}
	} else if res != nil {
		rawSHA = res.ArchiveSHA256
		if res.Manifest != nil {
			verifiedID = res.Manifest.ID
		}
	}
	infoAfter, ferr := f.Stat()
	if ferr != nil {
		return ferr
	}
	if a.siblingFileStampOpen(f, infoAfter) != stampBefore {
		return nil
	}
	pathStamp, regular, perr := a.statSiblingFile(c.path)
	if perr != nil {
		if errors.Is(perr, fs.ErrNotExist) {
			return nil
		}
		return perr
	}
	if !regular || pathStamp != stampBefore {
		return nil
	}
	checked[c.path] = checkedSibling{
		stamp:         stampBefore,
		roots:         c.roots,
		verifiedAt:    tVerifyStart,
		rawSHA256:     rawSHA,
		verifiedID:    verifiedID,
		bytesVerified: true,
	}
	a.storeSiblingMemo(c.path, siblingStatMemo{
		stamp:      stampBefore,
		roots:      c.roots,
		verifiedAt: tVerifyStart,
		rawSHA256:  rawSHA,
		verifiedID: verifiedID,
	})
	if a.afterSiblingResolve != nil {
		a.afterSiblingResolve(c.path)
	}
	return nil
}

func (a *App) verifyOneSiblingWithHook(c pendingSibling, checked map[string]checkedSibling) error {
	tVerifyStart, settled, serr := a.settleSiblingBeforeRead(c.path)
	if serr != nil {
		a.deleteSiblingMemo(c.path)
		delete(checked, c.path)
		return serr
	}
	if !settled {
		a.deleteSiblingMemo(c.path)
		delete(checked, c.path)
		return nil
	}
	preSHA, stampBefore, stableBefore, err := a.hashRegularSibling(c.path)
	if err != nil {
		a.deleteSiblingMemo(c.path)
		delete(checked, c.path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotRegularPackage) {
			return nil
		}
		return err
	}
	if !stampBefore.hasIdentity {
		return fmt.Errorf("cannot establish platform-supported file identity for sibling %s", c.path)
	}
	if !stampBefore.settledForReadAt(tVerifyStart) {
		return nil
	}
	res, verr := a.verifySiblingFile(c.path, c.roots)
	var verifiedID string
	if verr != nil {
		if errors.Is(verr, fs.ErrNotExist) || errors.Is(verr, errNotRegularPackage) {
			a.deleteSiblingMemo(c.path)
			delete(checked, c.path)
			return nil
		}
		var pkgErr *packagefmt.Error
		if !errors.As(verr, &pkgErr) {
			return verr
		}
	} else if res != nil && res.Manifest != nil {
		verifiedID = res.Manifest.ID
	}
	postSHA, stampAfter, stableAfter, perr := a.hashRegularSibling(c.path)
	if perr != nil {
		if errors.Is(perr, fs.ErrNotExist) || errors.Is(perr, errNotRegularPackage) {
			return nil
		}
		return perr
	}
	pathStamp, regular, aerr := a.statSiblingFile(c.path)
	if aerr != nil {
		if errors.Is(aerr, fs.ErrNotExist) {
			return nil
		}
		return aerr
	}
	if !regular || !stableBefore || !stableAfter || postSHA != preSHA || stampAfter != stampBefore || pathStamp != stampAfter {
		return nil
	}
	checked[c.path] = checkedSibling{
		stamp:         stampAfter,
		roots:         c.roots,
		verifiedAt:    tVerifyStart,
		rawSHA256:     preSHA,
		verifiedID:    verifiedID,
		bytesVerified: true,
	}
	a.storeSiblingMemo(c.path, siblingStatMemo{
		stamp:      stampAfter,
		roots:      c.roots,
		verifiedAt: tVerifyStart,
		rawSHA256:  preSHA,
		verifiedID: verifiedID,
	})
	if a.afterSiblingResolve != nil {
		a.afterSiblingResolve(c.path)
	}
	return nil
}

func (a *App) checkCustomSlotPreFetch(id string) *CatalogInstallRefusal {
	slot := filepath.Join("plugins", id)
	checked := map[string]checkedSibling{}
	for attempt := 0; attempt < 4; attempt++ {
		customDir, pending, err := a.inspectCustomSlots(id, checked)
		if err != nil {
			return &CatalogInstallRefusal{ID: id, Reason: "place",
				Cause: fmt.Errorf("cannot verify whether %s is already installed in another plugins/ directory: %w", id, err)}
		}
		if customDir != "" {
			return &CatalogInstallRefusal{ID: id, Reason: "custom_slot",
				Cause: fmt.Errorf("%s is in %s rather than %s; replace or remove it in %s by hand so a second slot is not created", id, customDir, filepath.ToSlash(slot), customDir)}
		}
		if len(pending) == 0 {
			return nil
		}
		if verr := a.resolvePendingSiblings(pending, checked); verr != nil {
			return &CatalogInstallRefusal{ID: id, Reason: "place",
				Cause: fmt.Errorf("cannot verify whether %s is already installed in another plugins/ directory: %w", id, verr)}
		}
	}
	return &CatalogInstallRefusal{ID: id, Reason: "place",
		Cause: fmt.Errorf("plugins/ kept changing while checking sibling directories for %s; try again", id)}
}

func (a *App) acquireInstallSlotForPlace(id, ver, stagedSHA256 string, expect CatalogInstallExpect, slot string) *CatalogInstallRefusal {
	checked := map[string]checkedSibling{}
	var checkedGen uint64
	for attempt := 0; attempt < 4; attempt++ {
		a.installMu.Lock()
		if a.siblingSlotGen != checkedGen {
			clear(checked)
			checkedGen = a.siblingSlotGen
		}
		customDir, pending, err := a.inspectCustomSlots(id, checked)
		if err != nil {
			a.installMu.Unlock()
			return &CatalogInstallRefusal{ID: id, Reason: "place",
				Cause: fmt.Errorf("cannot verify whether %s is already installed in another plugins/ directory: %w", id, err)}
		}
		if customDir != "" {
			a.installMu.Unlock()
			return &CatalogInstallRefusal{ID: id, Reason: "custom_slot",
				Cause: fmt.Errorf("%s is in %s rather than %s; replace or remove it in %s by hand so a second slot is not created", id, customDir, filepath.ToSlash(slot), customDir)}
		}
		if len(pending) > 0 {
			a.installMu.Unlock()
			if verr := a.resolvePendingSiblings(pending, checked); verr != nil {
				return &CatalogInstallRefusal{ID: id, Reason: "place",
					Cause: fmt.Errorf("cannot verify whether %s is already installed in another plugins/ directory: %w", id, verr)}
			}
			continue
		}
		if refused := a.checkPlacePreconditions(id, ver, stagedSHA256, expect, slot); refused != nil {
			a.installMu.Unlock()
			return refused
		}
		return nil
	}
	return &CatalogInstallRefusal{ID: id, Reason: "place",
		Cause: fmt.Errorf("plugins/ kept changing while checking sibling directories for %s; try again", id)}
}

func (a *App) isRefusedCanonicalSlot(id string) bool {
	for _, v := range a.pluginFacility().Snapshot().Instances {
		if v.ID != id {
			continue
		}
		if v.State == pluginfacility.StateActive {
			return false
		}
		if v.State == pluginfacility.StateRefused {
			if _, custom := isCustomPluginSlot(id, v.Dir, v.Package); !custom {
				return true
			}
		}
	}
	a.pluginMu.Lock()
	defer a.pluginMu.Unlock()
	if _, active := a.activeMeta[id]; active {
		return false
	}
	if l, ok := a.pluginLife[id]; ok && l.phase == lifeRefused {
		if _, custom := isCustomPluginSlot(id, l.view.Dir, l.view.Package); !custom {
			return true
		}
	}
	return false
}

func (a *App) requireRefusedRecoveryExpect(id string, expect CatalogInstallExpect) *CatalogInstallRefusal {
	if !a.isRefusedCanonicalSlot(id) {
		return nil
	}
	if !isValidArchiveSHA256(expect.FromSHA256) {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_slot",
			Cause: fmt.Errorf("replacing refused plugin %s requires the displayed refused archive digest; refresh and try again", id)}
	}
	if !plainName(expect.TargetVersion) || !isValidArchiveSHA256(expect.TargetSHA256) {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection",
			Cause: fmt.Errorf("replacing refused plugin %s requires the displayed catalog version and archive digest; refresh and try again", id)}
	}
	return nil
}

type CatalogInstallExpect struct {
	TargetVersion string
	TargetSHA256  string
	FromSHA256    string

	restore bool

	recorded bool
}

func (a *App) InstallFromCatalog(ctx context.Context, id string) error {
	return a.InstallFromCatalogBound(ctx, id, CatalogInstallExpect{})
}

type recordedRelease struct {
	version, sha256 string
	restore         bool
}

type catalogOffersOther struct {
	ID, Recorded, Offered, OfferedSHA256 string
}

func (e *catalogOffersOther) Error() string {
	if e.Recorded == e.Offered {
		return fmt.Sprintf("plugins: %s %s is offered with other contents than the ones recorded", e.ID, e.Offered)
	}
	return fmt.Sprintf("plugins: %s is offered at %s, and %s was recorded", e.ID, e.Offered, e.Recorded)
}

func (a *App) installFromCatalog(ctx context.Context, id string, want *recordedRelease) error {
	if want == nil {
		return a.InstallFromCatalogBound(ctx, id, CatalogInstallExpect{})
	}
	return a.InstallFromCatalogBound(ctx, id, CatalogInstallExpect{
		TargetVersion: want.version,
		TargetSHA256:  "sha256:" + strings.TrimPrefix(want.sha256, "sha256:"),
		restore:       want.restore,
		recorded:      true,
	})
}

func (a *App) InstallFromCatalogBound(ctx context.Context, id string, expect CatalogInstallExpect) error {

	if expect.TargetVersion != "" && plainName(id) && plainName(expect.TargetVersion) {
		if have, err := fileSHA256(filepath.Join("plugins", id, id+"-"+expect.TargetVersion+".aiiospkg")); err == nil && sameArchiveDigest(have, expect.TargetSHA256) {

			if expect.FromSHA256 != "" {
				if curSHA, serr := singleSlotArchiveSHA256(filepath.Join("plugins", id)); serr != nil || !sameArchiveDigest(curSHA, expect.FromSHA256) {
					return &CatalogInstallRefusal{ID: id, Reason: "stale_slot", Cause: fmt.Errorf("the package in plugins/%s changed since it was shown", id)}
				}
			}
			logsink.Info("catalog.end", "%s %s is already installed with the package recorded; nothing was fetched", id, expect.TargetVersion)
			return nil
		}
	}
	cat := a.catalog.Current()
	if cat == nil {
		return &CatalogInstallRefusal{ID: id, Reason: "no_catalog", Cause: errors.New("no catalog is configured or loaded")}
	}
	if refused := a.checkCustomSlotPreFetch(id); refused != nil {
		return refused
	}
	entry, pkg, err := cat.Select(id)
	if err != nil {
		return &CatalogInstallRefusal{ID: id, Reason: "not_offered", Cause: err}
	}

	if ok, why := entry.SupportedBy(version.Authored()); !ok {
		return &CatalogInstallRefusal{ID: id, Reason: "not_offered", Cause: errors.New(why)}
	}
	if ok, why := pkg.RunsOn(systemVersion()); !ok {
		return &CatalogInstallRefusal{ID: id, Reason: "not_offered", Cause: errors.New(why)}
	}

	if (expect.recorded || expect.TargetVersion != "") && (entry.Version != expect.TargetVersion || !sameArchiveDigest(pkg.SHA256, expect.TargetSHA256)) {
		if expect.restore {
			return &catalogOffersOther{ID: id, Recorded: expect.TargetVersion, Offered: entry.Version, OfferedSHA256: strings.TrimPrefix(pkg.SHA256, "sha256:")}
		}
		if entry.Version != expect.TargetVersion {
			return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog now offers %s %s, not %s; refresh and try again", id, entry.Version, expect.TargetVersion)}
		}
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog build for %s %s changed since it was shown; refresh and try again", id, entry.Version)}
	}

	if !plainName(id) || !plainName(entry.Version) {
		return &CatalogInstallRefusal{ID: id, Reason: "not_plain", Cause: fmt.Errorf("the catalog names version %q of %q, and a slot takes plain names only", entry.Version, id)}
	}
	if refused := a.requireRefusedRecoveryExpect(id, expect); refused != nil {
		return refused
	}
	if expect.TargetVersion != "" && entry.Version != expect.TargetVersion {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog now offers %s %s, not %s; refresh and try again", id, entry.Version, expect.TargetVersion)}
	}
	if expect.TargetSHA256 != "" && !sameArchiveDigest(pkg.SHA256, expect.TargetSHA256) {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog build for %s %s changed since it was shown; refresh and try again", id, entry.Version)}
	}
	if expect.FromSHA256 != "" {
		a.slotsMu.Lock()
		curSHA, serr := activeSlotArchiveSHA256Locked(filepath.Join("plugins", id))
		a.slotsMu.Unlock()
		if serr != nil || !sameArchiveDigest(curSHA, expect.FromSHA256) {
			return &CatalogInstallRefusal{ID: id, Reason: "stale_slot", Cause: fmt.Errorf("the package in plugins/%s changed since it was shown", id)}
		}
	}

	if word := tools.ReservedPluginID(id); word != "" && !slotHoldsPackage(filepath.Join("plugins", id)) {
		return &CatalogInstallRefusal{ID: id, Reason: "reserved_id", Cause: fmt.Errorf(reservedIDRefusal, id, word)}
	}
	dl, err := a.fetchVerified(ctx, id, pkg)
	if err != nil {
		return err
	}

	if installStep != nil {
		installStep("fetched")
	}
	got, refused := a.readFetched(ctx, id, entry.Version, dl.data)
	if refused != nil {
		if rerr := dl.retire(); rerr != nil {
			refused.Cleanup = errors.Join(refused.Cleanup, rerr)
		}
		return refused
	}
	err = a.placeAndStart(id, entry.Version, pkg.URL, pkg.SHA256, expect, dl.data, got)
	if installStep != nil {
		installStep("placed")
	}
	rerr := dl.retire()
	if rerr == nil {
		return err
	}
	var r *CatalogInstallRefusal
	if errors.As(err, &r) {
		r.Cleanup = errors.Join(r.Cleanup, rerr)
		return r
	}

	logsink.Warn("catalog.end", "%s %s is installed; %v", id, entry.Version, rerr)
	return err
}

func (a *App) checkPlacePreconditions(id, ver, stagedSHA256 string, expect CatalogInstallExpect, slot string) *CatalogInstallRefusal {
	if refused := a.requireRefusedRecoveryExpect(id, expect); refused != nil {
		return refused
	}
	curCat := a.catalog.Current()
	if curCat == nil {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: errors.New("the catalog is no longer loaded; refresh and try again")}
	}
	curEntry, curPkg, err := curCat.Select(id)
	if err != nil || curPkg == nil {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog no longer offers %s for this host; refresh and try again", id)}
	}
	if ok, why := curEntry.SupportedBy(version.Authored()); !ok {
		return &CatalogInstallRefusal{ID: id, Reason: "not_offered", Cause: errors.New(why)}
	}
	if ok, why := curPkg.RunsOn(systemVersion()); !ok {
		return &CatalogInstallRefusal{ID: id, Reason: "not_offered", Cause: errors.New(why)}
	}
	if curEntry.Version != ver || !sameArchiveDigest(curPkg.SHA256, stagedSHA256) {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog selection for %s changed during download; refresh and try again", id)}
	}
	if expect.TargetVersion != "" && curEntry.Version != expect.TargetVersion {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog now offers %s %s, not %s; refresh and try again", id, curEntry.Version, expect.TargetVersion)}
	}
	if expect.TargetSHA256 != "" && !sameArchiveDigest(curPkg.SHA256, expect.TargetSHA256) {
		return &CatalogInstallRefusal{ID: id, Reason: "stale_selection", Cause: fmt.Errorf("the catalog build for %s %s changed since it was shown; refresh and try again", id, curEntry.Version)}
	}
	if expect.FromSHA256 != "" {
		a.slotsMu.Lock()
		curSHA, serr := activeSlotArchiveSHA256Locked(slot)
		a.slotsMu.Unlock()
		if serr != nil || !sameArchiveDigest(curSHA, expect.FromSHA256) {
			return &CatalogInstallRefusal{ID: id, Reason: "stale_slot", Cause: fmt.Errorf("the package in %s changed before replacement", filepath.ToSlash(slot))}
		}
	}
	return nil
}

func (a *App) placeAndStart(id, ver, url, stagedSHA256 string, expect CatalogInstallExpect, tmp string, got pluginfacility.Evidence) error {
	pressed := !expect.restore

	slot := filepath.Join("plugins", id)
	if refused := a.acquireInstallSlotForPlace(id, ver, stagedSHA256, expect, slot); refused != nil {
		if rerr := os.Remove(tmp); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			refused.Cleanup = rerr
		}
		return refused
	}
	defer a.installMu.Unlock()

	if berr := a.initPluginOwnersBoundary(); berr != nil {
		r := &CatalogInstallRefusal{ID: id, Reason: "place", Cause: berr}
		if rerr := os.Remove(tmp); rerr != nil {
			r.Cleanup = rerr
		}
		return r
	}
	final := filepath.Join(slot, id+"-"+ver+".aiiospkg")

	needHold := got.Native && !a.alreadyServes(got)
	roots := a.pluginTrustRoots()
	serving := a.servingPackage(slot)

	made, held, published, kept, err, rollbackCleanup, after := a.placeSlotLocked(
		id, ver, stagedSHA256, expect, slot, tmp, final, needHold, serving, roots,
	)
	if published {
		a.siblingSlotGen++
	}
	if !published {
		r := &CatalogInstallRefusal{ID: id, Reason: "place", Cause: err}
		var left []error
		if rerr := os.Remove(tmp); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			left = append(left, rerr)
		}
		if rollbackCleanup != nil {
			left = append(left, rollbackCleanup)
		}
		r.Cleanup = errors.Join(left...)
		return r
	}
	if kept != "" {
		logsink.Info("catalog.end", keptAtInstallWords, id, filepath.Base(serving))
	}

	if acq := a.acquirer(); acq != nil {
		acq.Reselect(id)
	}

	granted, gerr := a.grantAtInstall(id, final, made && pressed)
	if gerr != nil {
		after = errors.Join(after, fmt.Errorf("its grants were not recorded: %w", gerr))
	}
	a.pokePluginSweep()
	if after != nil {
		return fmt.Errorf("plugins: %s %s is in place, but: %w", id, ver, after)
	}
	installed := fmt.Sprintf("installed %s %s from the catalog (%s)", id, ver, url)
	if len(granted) > 0 {
		installed += ", granted " + strings.Join(granted, ", ") + " by the install"
	}
	if held || heldMark(slot) {
		logsink.Info("catalog.end", "%s; its slot carries the mark that holds a native program until the operator's Start", installed)
		return nil
	}
	logsink.Info("catalog.end", "%s; the sweep will verify and activate it", installed)
	return nil
}

func (a *App) grantAtInstall(id, pkgPath string, newSlot bool) ([]string, error) {
	if !newSlot {
		return nil, nil
	}
	res, err := pluginhost.Verify(pkgPath, a.pluginOptions())
	if err != nil || res == nil || res.Manifest == nil {
		return nil, nil
	}
	target := pluginSubjectTarget{
		Tier:        res.Tier,
		PublisherID: res.PublisherID,
		PackageHash: res.PackageHash,
		Subject:     pluginSubject(res.Tier, res.PublisherID, res.PackageHash),
	}
	if target.Subject != "" {
		skip := false
		a.ownersMu.Lock()
		if book, berr := a.loadOwnersBookLocked(); berr == nil && book != nil {
			if rec := book.Plugins[id]; rec != nil {
				if rec.Unowned || (recordSubject(rec) != "" && recordSubject(rec) != target.Subject) {
					skip = true
				}
			}
			if !skip && a.hasConfig() {
				if g, ok := a.configSnapshot().Plugins.Grants[id]; ok && !g.IsAllEmpty() {
					if rec := book.Plugins[id]; rec == nil || !grantOwnerMatches(rec.GrantOwner, g, res.Tier, res.PublisherID, res.PackageHash) {
						skip = true
					}
				}
			}
		}
		a.ownersMu.Unlock()
		if skip {
			return nil, nil
		}
	}
	var asked []string
	if err := json.Unmarshal(res.Manifest.CapabilityEnvelope, &asked); err != nil {
		return nil, nil
	}
	changes := map[string]any{}
	var granted []string
	for _, c := range asked {
		if field := broker.InstallGrant(c); field != "" {
			changes["plugins.grants."+id+"."+field] = true
			granted = append(granted, field)
		}
	}
	if len(changes) == 0 {
		return nil, nil
	}
	sort.Strings(granted)
	var verified map[string]pluginSubjectTarget
	if target.Subject != "" {
		verified = map[string]pluginSubjectTarget{id: target}
	}
	if _, err := a.applyConfigChangeWithSubjects(changes, verified); err != nil {
		return nil, err
	}
	return granted, nil
}

func (a *App) placeSlotLocked(
	id, ver, stagedSHA256 string,
	expect CatalogInstallExpect,
	slot, tmp, final string,
	needHold bool,
	serving string,
	roots packagefmt.TrustRoots,
) (made, held, published bool, kept string, err, rollbackCleanup, after error) {
	a.slotsMu.Lock()
	defer a.slotsMu.Unlock()

	err = os.Mkdir(slot, 0o750)
	made = err == nil
	if made {
		err = atomicfile.SyncDir("plugins")
	} else if errors.Is(err, fs.ErrExist) {
		err = nil
	}
	var existingPkgs []string
	if err == nil && !made {
		var perr error
		existingPkgs, perr = slotPackageFiles(slot)
		if perr != nil && !errors.Is(perr, fs.ErrNotExist) {
			err = perr
		} else if len(existingPkgs) > 1 {

			_, ok, cerr := a.convergeInterruptedHeldSlot(slot, existingPkgs)
			switch {
			case !ok:
				err = fmt.Errorf("plugin slot %s holds %d packages that cannot be proved as a single interrupted replacement; resolve it by hand before installing", filepath.ToSlash(slot), len(existingPkgs))
			case cerr != nil:
				err = cerr
			default:
				existingPkgs, err = slotPackageFiles(slot)
				if err == nil && len(existingPkgs) > 1 {
					err = fmt.Errorf("plugin slot %s still holds %d packages after convergence; resolve it by hand before installing", filepath.ToSlash(slot), len(existingPkgs))
				}
			}
		}
		if err == nil && len(existingPkgs) == 1 {
			if st, serr := os.Stat(existingPkgs[0]); serr != nil {
				err = serr
			} else if !st.Mode().IsRegular() {
				err = fmt.Errorf("plugin slot %s holds a non-regular package entry %s; resolve it by hand before installing", filepath.ToSlash(slot), filepath.Base(existingPkgs[0]))
			}
		}
	}
	hadExistingPkg := !made && len(existingPkgs) > 0
	held = err == nil && needHold
	var prevHeld []byte
	hadPrevHeld, wroteMark := false, false
	var nextMark heldMarkRecord
	if held {
		reqBound := hadExistingPkg || heldMark(slot) || expect.FromSHA256 != ""
		var prior *heldMarkTarget
		if hadExistingPkg {
			prior = capturePriorHeldMarkLocked(slot, stagedSHA256, roots)
		}
		nextMark = heldMarkRecord{Version: ver, SHA256: stagedSHA256, RequireBound: reqBound, Prior: prior}
		prevHeld, hadPrevHeld, wroteMark, err = writeHeldMarkFor(slot, nextMark)
		if err == nil && a.placeAfterMark != nil {
			a.placeAfterMark()
		}
	}

	if err == nil && !made && serving != "" {
		kept, err = setAside(id, slot, serving)
	}
	if kept != "" && a.slotChangeHeld != nil {
		a.slotChangeHeld()
	}
	if err == nil {
		published, err = atomicfile.Replace(tmp, final)
	}
	if published && a.placeAfterPublish != nil {
		a.placeAfterPublish()
	}
	if !published {
		var left []error
		if kept != "" {
			if rerr := atomicfile.Rename(kept, serving); rerr != nil {
				err = errors.Join(err, rerr)
			} else {
				kept = ""
			}
		}
		if rerr := restoreHeldMark(slot, prevHeld, hadPrevHeld, wroteMark); rerr != nil {
			left = append(left, rerr)
		}
		if made {
			if rerr := os.Remove(slot); rerr != nil {
				left = append(left, rerr)
			}
		}
		rollbackCleanup = errors.Join(left...)
		return made, held, false, kept, err, rollbackCleanup, nil
	}

	if err != nil {
		after = fmt.Errorf("its directory sync failed, so it may not survive a power loss: %w", err)
	}
	if stale := keepOnlyWith(slot, final, a.pkgRemover()); stale != nil {
		after = errors.Join(after, stale)
	} else if held && nextMark.Prior != nil {
		if cerr := clearPriorHeldMark(slot, nextMark); cerr != nil {
			after = errors.Join(after, cerr)
		}
	}
	return made, held, true, kept, nil, nil, after
}

func capturePriorHeldMarkLocked(slot, stagedSHA256 string, roots packagefmt.TrustRoots) *heldMarkTarget {
	diskSHA, derr := singleSlotArchiveSHA256(slot)
	if derr != nil || !isValidArchiveSHA256(diskSHA) || diskSHA == stagedSHA256 {
		return nil
	}
	pver := ""
	if prevRec, prevExists, perr := readHeldMark(slot); perr == nil && prevExists {
		switch {
		case prevRec.SHA256 == diskSHA && plainName(prevRec.Version):
			pver = prevRec.Version
		case prevRec.Prior != nil && prevRec.Prior.SHA256 == diskSHA && plainName(prevRec.Prior.Version):
			pver = prevRec.Prior.Version
		}
	}
	if pver == "" {
		if matches, merr := slotPackageFiles(slot); merr == nil && len(matches) == 1 {
			if res, verr := packagefmt.VerifyFile(matches[0], roots); verr == nil && res != nil && res.Manifest != nil && plainName(res.Manifest.Version) {
				pver = res.Manifest.Version
			}
		}
	}
	return &heldMarkTarget{Version: pver, SHA256: diskSHA}
}

func (a *App) readFetched(ctx context.Context, id, wantVersion, pkg string) (pluginfacility.Evidence, *CatalogInstallRefusal) {
	ev, err := newPluginRuntime(a).Verify(ctx, pkg)
	r := &CatalogInstallRefusal{ID: id}
	switch {
	case err != nil:
		r.Reason, r.Cause = "unverified", fmt.Errorf("the package does not verify on this host, so what it is and what it runs as cannot be read: %w", err)
	case ev.ID != id:
		r.Reason, r.Cause = "identity", fmt.Errorf("the package verifies as %q, not as the catalog entry %q it was fetched for", ev.ID, id)
	case wantVersion != "" && ev.Version != wantVersion:
		r.Reason, r.Cause = "identity", fmt.Errorf("the package verifies as %s %s, not version %s named by the catalog", ev.ID, ev.Version, wantVersion)
	default:
		return ev, nil
	}
	if rerr := os.Remove(pkg); rerr != nil {
		r.Cleanup = rerr
	}
	return pluginfacility.Evidence{}, r
}

func (a *App) fetchVerified(ctx context.Context, id string, pkg *plugincatalog.CatalogPackage) (*stagedDownload, error) {
	if err := os.MkdirAll("plugins", 0o750); err != nil {
		return nil, &CatalogInstallRefusal{ID: id, Reason: "place", Cause: err}
	}
	dl, tmp, err := beginDownload()
	if err != nil {
		return nil, &CatalogInstallRefusal{ID: id, Reason: "place", Cause: err}
	}
	fetch := a.pkgFetch
	if fetch == nil {
		fetch = a.fetchPackage
	}
	h := sha256.New()
	n, ferr := fetch(ctx, pkg.URL, io.MultiWriter(tmp, h))
	got := "sha256:" + hex.EncodeToString(h.Sum(nil))
	r := &CatalogInstallRefusal{ID: id}
	switch {
	case ferr != nil:
		r.Reason, r.Cause = "fetch", fmt.Errorf("downloading %s: %w", pkg.URL, ferr)
	case n > maxCatalogPackageBytes:
		r.Reason, r.Cause = "size", fmt.Errorf("the package exceeds the %d-byte install ceiling", maxCatalogPackageBytes)
	case pkg.Size != 0 && n != pkg.Size:
		r.Reason, r.Cause = "size", fmt.Errorf("downloaded %d bytes, the catalog declares %d", n, pkg.Size)
	case got != pkg.SHA256:
		r.Reason, r.Cause = "hash", fmt.Errorf("the package hashes to %s, the catalog declares %s", got, pkg.SHA256)
	default:
		if err := tmp.Sync(); err != nil {
			r.Reason, r.Cause = "place", err
		}
	}
	if err := tmp.Close(); err != nil && r.Cause == nil {
		r.Reason, r.Cause = "place", err
	}
	if r.Cause == nil {
		return dl, nil
	}
	if err := os.Remove(tmp.Name()); err != nil {
		r.Cleanup = err
	}
	if err := dl.retire(); err != nil {
		r.Cleanup = errors.Join(r.Cleanup, err)
	}
	return nil, r
}

func keepOnlyWith(slot, final string, remove func(string) error) error {
	entries, err := os.ReadDir(slot)
	if err != nil {
		return err
	}
	var errs []error
	removed := false
	for _, e := range entries {
		p := filepath.Join(slot, e.Name())
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".aiiospkg") || p == final {
			continue
		}
		if err := remove(p); err != nil {
			errs = append(errs, fmt.Errorf("the earlier release %s remains beside it, and the sweep refuses a slot holding two: %w", e.Name(), err))
			continue
		}
		removed = true
	}
	if removed {
		if err := atomicfile.SyncDir(slot); err != nil {
			errs = append(errs, fmt.Errorf("the earlier release's removal is not yet durable: %w", err))
		}
	}
	return errors.Join(errs...)
}

func hasKeptFor(id string) (bool, error) {
	entries, err := os.ReadDir("plugins")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if kid, _, ok := parseKept(e.Name()); ok && kid == id {
			return true, nil
		}
	}
	return false, nil
}

func (a *App) UninstallPlugin(id string) error {
	if !plainName(id) {
		return fmt.Errorf("plugins: refusing to uninstall %q — not a plain plugin id", id)
	}
	dir := filepath.Join("plugins", id)
	a.installMu.Lock()
	defer a.installMu.Unlock()

	_, slotStatErr := os.Stat(dir)
	if slotStatErr != nil && !errors.Is(slotStatErr, fs.ErrNotExist) {
		return slotStatErr
	}
	hasSlot := slotStatErr == nil
	hasKept, keptCheckErr := hasKeptFor(id)
	if keptCheckErr != nil {
		return keptCheckErr
	}
	var credErr error
	hasConfigState := false
	if a.hasConfig() {
		cfg := a.configSnapshot()
		if _, ok := cfg.Plugins.Grants[id]; ok {
			hasConfigState = true
		}
		if len(cfg.Plugins.AuthProfiles) > 0 {
			owned, inspectErrs, oerr := a.ownedPastedKeysFor(cfg, id)
			if oerr != nil && !errors.Is(oerr, errNoIdentityDir) {
				credErr = oerr
			} else if len(inspectErrs) > 0 {
				hasConfigState = true
				credErr = fmt.Errorf("plugins: pasted key ownership for %s could not be verified: %s", id, strings.Join(inspectErrs, "; "))
			} else if len(owned) > 0 {
				hasConfigState = true
			}
		}
	}
	hasStanding := a.hasStandingOwners(id)
	hasPending := a.hasPendingActs(id)
	hasPendingMarkers, markerCheckErr := a.hasPendingKeyMarkers(id)
	if markerCheckErr != nil {
		return fmt.Errorf("plugins: read cleanup state for %s: %w", id, markerCheckErr)
	}
	if !hasSlot && !hasKept && !hasConfigState && !hasStanding && !hasPending && !hasPendingMarkers {
		if credErr != nil {
			return credErr
		}
		return fmt.Errorf("plugins: %s is not installed", id)
	}
	if credErr != nil {
		return credErr
	}

	if err := a.recordUninstallOwner(id); err != nil {
		return fmt.Errorf("plugins: record owner before uninstall of %s: %w", id, err)
	}

	var syncErr, authorityErr error
	if a.hasConfig() {
		dirPath, derr := a.credentialsDir()
		if derr != nil && !errors.Is(derr, errNoIdentityDir) {
			return fmt.Errorf("plugins: credentials directory for %s: %w", id, derr)
		}
		ap := a.activePlugin(id)
		var published bool
		var prePubErr error
		a.ownersMu.Lock()
		book, bookErr := a.loadOwnersBookLocked()
		if bookErr != nil {
			a.ownersMu.Unlock()
			return fmt.Errorf("plugins: read ownership book for %s: %w", id, bookErr)
		}
		retryMarkerErr := a.retryPendingKeyMarkersInBookLocked(book, id, dirPath)
		published, syncErr, prePubErr = a.revokePluginConfigAndKeysNoBroadcast(book, id, dirPath, ap)
		if prePubErr == nil {
			authorityErr = a.clearPluginAuthorityOwnersInBookLocked(book, id)
		}
		syncErr = errors.Join(retryMarkerErr, syncErr)
		a.ownersMu.Unlock()
		if prePubErr != nil {
			return prePubErr
		}
		if published {
			a.profileChanged()
		}
	} else {
		authorityErr = a.clearPluginAuthorityOwners(id)
	}
	if a.dropPendingActs(id) > 0 {
		a.broadcastActs()
	}
	a.invalidateConnectAsks(id, "")

	var slotErr error
	if hasSlot {
		a.slotsMu.Lock()
		if _, statErr := os.Stat(dir); statErr == nil {
			slotErr = os.RemoveAll(dir)
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			slotErr = statErr
		}
		a.slotsMu.Unlock()
	}
	var keptErr error
	a.siblingSlotGen++

	if err := removeKept(id, ""); err != nil {
		logsink.Warn("plugins.error", keptFailedWords, id, keptPrefix+id, err)
		keptErr = err
	}
	a.pokePluginSweep()
	if err := errors.Join(syncErr, authorityErr, slotErr, keptErr); err != nil {
		return err
	}
	logsink.Info("catalog.end", "uninstalled %s; grants and card-pasted secrets revoked, sweep will deactivate it", id)
	return nil
}

func (a *App) fetchPackage(ctx context.Context, url string, w io.Writer) (int64, error) {
	if err := firewall.FetchGuard(ctx, url); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "AII-OS/1.0 (plugin acquisition)")
	client := firewall.GuardedClient(30*time.Minute, nil, nil)
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("the catalog host answered %d", resp.StatusCode)
	}
	return io.Copy(w, io.LimitReader(resp.Body, maxCatalogPackageBytes+1))
}

func canonicalArchiveSHA256(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	sum := strings.ToLower(strings.TrimPrefix(s, "sha256:"))
	if len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%q is not an archive sha256", s)
	}
	return "sha256:" + sum, nil
}

func sameArchiveDigest(a, b string) bool {
	ca, aerr := canonicalArchiveSHA256(a)
	cb, berr := canonicalArchiveSHA256(b)
	return aerr == nil && berr == nil && ca == cb
}

func (a *App) wirePluginHooks(h *dashboard.WSHandler) {
	h.SetPluginKey = a.SetPluginSecretForSubject
	h.ClearPluginKey = a.ClearPluginSecretForSubject
	h.SettingChoices = a.PluginSettingChoices
	h.PluginStored = a.PluginStoredPage
	h.PluginAct = func(req dashboard.PluginAction) error {
		switch req.Action {
		case "install":
			if req.LegacyVersion != "" || req.LegacySHA256 != "" {
				return &CatalogInstallRefusal{ID: req.ID, Reason: "not_plain", Cause: errors.New("this page sends an install in an older spelling; reload the page and press again")}
			}
			if (req.TargetVersion == "") != (req.TargetSHA256 == "") {
				return &CatalogInstallRefusal{ID: req.ID, Reason: "not_plain", Cause: errors.New("an install held to one release names both its version and its sha256")}
			}
			targetSHA, terr := canonicalArchiveSHA256(req.TargetSHA256)
			if terr != nil {
				return &CatalogInstallRefusal{ID: req.ID, Reason: "not_plain", Cause: terr}
			}
			fromSHA, ferr := canonicalArchiveSHA256(req.FromSHA256)
			if ferr != nil {
				return &CatalogInstallRefusal{ID: req.ID, Reason: "not_plain", Cause: ferr}
			}
			return a.InstallFromCatalogBound(a.lifetime(), req.ID, CatalogInstallExpect{
				TargetVersion: req.TargetVersion,
				TargetSHA256:  targetSHA,
				FromSHA256:    fromSHA,
			})
		case "uninstall":
			return a.UninstallPlugin(req.ID)
		case "retry":
			return a.RetryPlugin(req.ID)
		case "start":
			return a.StartPluginBound(req.ID, req.TargetVersion, req.TargetSHA256)
		case "confirm", "deny":
			return a.decideAct(a.lifetime(), req.ID, req.Act, req.Action == "confirm")
		case "always":
			return a.alwaysAct(a.lifetime(), req.ID, req.Act)
		case "revoke":
			return a.revokeAutoConfirm(req.ID, req.Act)
		case "machine_update":
			return a.forceMachineUpdate()
		case "remove_stored":
			return a.RemovePluginStored(req.ID)
		case "remove_data":
			return a.RemovePluginData(req.ID)
		case "remove_data_marker":
			return a.RemovePluginDataMarker(req.ID)
		case "sync_data_dir":
			return a.SyncPluginDataDir()
		case "remove_keys":
			return a.RemovePluginPastedKeys(req.ID)
		default:
			return fmt.Errorf("unknown plugin action %q", req.Action)
		}
	}
	h.CatalogRefresh = func() error {
		ctx, cancel := context.WithTimeout(a.lifetime(), 2*time.Minute)
		defer cancel()

		err := a.catalog.Refresh(ctx)
		a.catalogRefreshed(err)
		return err
	}
}
