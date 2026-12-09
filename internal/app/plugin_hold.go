package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/hold"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
)

const heldFile = "held"

const nativeHoldWords = "Runs as a native program; signed for %s. Not started yet: press Start when you have read this."

const (
	startNeedsLevel    = "autoload"
	startNeedsOperator = "operator_start"
)

type pluginStartRefusal struct {
	ID          string
	Requirement string
	Reason      string
}

func (r *pluginStartRefusal) Error() string { return r.Reason }

type heldMarkTarget struct {
	Version string `json:"version,omitempty"`
	SHA256  string `json:"sha256"`
}

type heldMarkRecord struct {
	Version      string          `json:"version"`
	SHA256       string          `json:"sha256"`
	RequireBound bool            `json:"require_bound,omitempty"`
	Prior        *heldMarkTarget `json:"prior,omitempty"`
}

func isValidArchiveSHA256(s string) bool {
	const prefix = "sha256:"
	if len(s) != len(prefix)+64 || !strings.HasPrefix(s, prefix) {
		return false
	}
	for i := len(prefix); i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func heldMark(slot string) bool {
	_, err := os.Lstat(filepath.Join(slot, heldFile))
	return !errors.Is(err, fs.ErrNotExist)
}

func readHeldMark(slot string) (rec heldMarkRecord, exists bool, err error) {
	raw, err := os.ReadFile(filepath.Join(slot, heldFile))
	if errors.Is(err, fs.ErrNotExist) {
		return heldMarkRecord{}, false, nil
	}
	if err != nil {
		return heldMarkRecord{}, true, err
	}
	if len(raw) == 0 {
		return heldMarkRecord{}, true, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return heldMarkRecord{}, true, fmt.Errorf("malformed hold mark: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return heldMarkRecord{}, true, errors.New("malformed hold mark: trailing data")
	}
	if !plainName(rec.Version) || !isValidArchiveSHA256(rec.SHA256) {
		return heldMarkRecord{}, true, errors.New("malformed hold mark: missing valid version or archive sha256")
	}
	if rec.Prior != nil {
		if !isValidArchiveSHA256(rec.Prior.SHA256) || (rec.Prior.Version != "" && !plainName(rec.Prior.Version)) {
			return heldMarkRecord{}, true, errors.New("malformed hold mark: invalid prior release binding")
		}
	}
	return rec, true, nil
}

func writeHeldMarkFor(slot string, rec heldMarkRecord) (prev []byte, hadPrev bool, wrote bool, err error) {
	markPath := filepath.Join(slot, heldFile)
	prev, rerr := os.ReadFile(markPath)
	switch {
	case rerr == nil:
		hadPrev = true
	case errors.Is(rerr, fs.ErrNotExist):
		hadPrev = false
	default:
		return nil, false, false, fmt.Errorf("the mark that holds a native plugin until Start could not be read: %w", rerr)
	}
	data, merr := json.Marshal(rec)
	if merr != nil {
		return prev, hadPrev, false, fmt.Errorf("the mark that holds a native plugin until Start could not be encoded: %w", merr)
	}
	data = append(data, '\n')
	pub, werr := atomicfile.WriteReplace(markPath, data, 0o640)
	if werr != nil {
		return prev, hadPrev, pub, fmt.Errorf("the mark that holds a native plugin until Start could not be written: %w", werr)
	}
	return prev, hadPrev, pub, nil
}

func restoreHeldMark(slot string, prev []byte, hadPrev, wrote bool) error {
	if !wrote {
		return nil
	}
	markPath := filepath.Join(slot, heldFile)
	if hadPrev {
		restored, err := atomicfile.WriteReplace(markPath, prev, 0o640)
		if err != nil {
			if restored {
				return fmt.Errorf("previous hold mark restored, but directory sync failed: %w", err)
			}
			return err
		}
		return nil
	}
	if err := os.Remove(markPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func clearPriorHeldMark(slot string, rec heldMarkRecord) error {
	rec.Prior = nil
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encoding finalized hold mark: %w", err)
	}
	data = append(data, '\n')
	published, err := atomicfile.WriteReplace(filepath.Join(slot, heldFile), data, 0o640)
	if err != nil {
		if published {
			return fmt.Errorf("finalized hold mark directory sync failed: %w", err)
		}
		return fmt.Errorf("finalizing hold mark: %w", err)
	}
	return nil
}

func writeHeldMark(slot string) (wrote bool, err error) {
	f, err := os.OpenFile(filepath.Join(slot, heldFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("the mark that holds a native plugin until Start could not be written: %w", err)
	}
	err = f.Close()
	if err == nil {
		err = atomicfile.SyncDir(slot)
	}
	if err != nil {
		return true, fmt.Errorf("the mark that holds a native plugin until Start could not be made durable: %w", err)
	}
	return true, nil
}

func (a *App) alreadyServes(ev pluginfacility.Evidence) bool {
	a.pluginMu.Lock()
	defer a.pluginMu.Unlock()
	meta, ok := a.activeMeta[ev.ID]
	if !ok || meta.owner == nil || meta.owner.Plugin == nil {
		return false
	}
	if packagefmt.NativeRuntime(meta.owner.Plugin.Runtime) {
		return true
	}
	return ev.PackageHash != "" && meta.owner.Hash == ev.PackageHash && meta.owner.ManifestHash == ev.ManifestHash
}

func (a *App) nativeHold(ev pluginfacility.Evidence) *pluginStartRefusal {
	if !ev.Native || ev.Package == "" || !heldMark(filepath.Dir(ev.Package)) || a.alreadyServes(ev) {
		return nil
	}
	signed := "nothing"
	if len(ev.Capabilities) > 0 {
		signed = strings.Join(ev.Capabilities, ", ")
	}
	return &pluginStartRefusal{ID: ev.ID, Requirement: startNeedsOperator, Reason: fmt.Sprintf(nativeHoldWords, signed)}
}

func (a *App) startRows() []dashboard.PluginPendingView {
	var kept []pluginfacility.Skip
	for _, sk := range a.pluginFacility().Skips() {
		if sk.Kind == pluginfacility.SkipPolicy {
			kept = append(kept, sk)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	autoload := ""
	a.cfgMu.RLock()
	if a.cfg != nil {
		autoload = a.cfg.Plugins.Autoload
	}
	a.cfgMu.RUnlock()
	minTier, _, ok := autoloadTier(autoload)
	if !ok {
		minTier = packagefmt.TierT1
	}
	var out []dashboard.PluginPendingView
	for _, sk := range kept {
		r := a.startRefusal(autoload, minTier, pluginfacility.Evidence{ID: sk.ID, Version: sk.Version, Package: sk.Package,
			ArchiveSHA256: sk.ArchiveSHA256, Tier: sk.Tier, Native: sk.Native, Capabilities: sk.Capabilities})
		switch {
		case r == nil:
			out = append(out, dashboard.PluginPendingView{ID: sk.ID, Version: sk.Version, Phase: lifeStarting,
				Summary: lifecycleText(pluginLifecycle{phase: lifeStarting})})
		case r.Requirement == startNeedsOperator:
			out = append(out, dashboard.PluginPendingView{
				ID: sk.ID, Version: sk.Version, Phase: lifeUnstarted,
				Summary: r.Reason, StartSHA256: sk.ArchiveSHA256,
			})
		}
	}
	return out
}

func (a *App) safeBootHeld() map[string]pendingMark {
	reason, safe := a.SafeMode()
	if !safe {
		return nil
	}
	marks, _ := filepath.Glob(filepath.Join("plugins", "*", heldFile))
	out := make(map[string]pendingMark, len(marks))
	for _, m := range marks {
		out[filepath.Base(filepath.Dir(m))] = pendingMark{phase: lifeHeld, text: safeHoldSentence(reason)}
	}
	return out
}

func (a *App) StartPlugin(id string) error {
	return a.StartPluginBound(id, "", "")
}

func (a *App) StartPluginBound(id, targetVersion, targetSHA256 string) error {
	if !plainName(id) {
		return fmt.Errorf("plugins: refusing to start %q — not a plain plugin id", id)
	}
	if h, held := a.Hold(); held {
		why := safeHoldSentence(h.Reason)
		if h.Waiting {
			why = "nothing new is activated " + hold.While + " (" + h.Reason + ")"
		}
		return fmt.Errorf("plugins: %s is not started: %s", id, why)
	}
	removed, err := a.removeHeldMarkBound(id, targetVersion, targetSHA256)
	if err != nil {
		return err
	}
	if removed {

		a.pluginFacility().Retry(id)
		logsink.Info("plugins.decision", "starting %s at the operator's word", id)
	}
	a.pokePluginSweep()
	return nil
}

func (a *App) pkgRemover() func(string) error {
	if a.removePkgFile != nil {
		return a.removePkgFile
	}
	return os.Remove
}

func matchInterruptedHeldPair(rec heldMarkRecord, pkgs []string) (intended, superseded string, ok bool, err error) {
	if rec.SHA256 == "" || rec.Prior == nil || rec.Prior.SHA256 == "" || rec.SHA256 == rec.Prior.SHA256 || len(pkgs) != 2 {
		return "", "", false, nil
	}
	for _, p := range pkgs {
		h, herr := archiveSHA256(p)
		if herr != nil {
			if errors.Is(herr, errNotRegularPackage) {
				return "", "", false, nil
			}
			return "", "", false, herr
		}
		switch h {
		case rec.SHA256:
			if intended != "" {
				return "", "", false, nil
			}
			intended = p
		case rec.Prior.SHA256:
			if superseded != "" {
				return "", "", false, nil
			}
			superseded = p
		default:
			return "", "", false, nil
		}
	}
	if intended == "" || superseded == "" {
		return "", "", false, nil
	}
	return intended, superseded, true, nil
}

func (a *App) removeSupersededArchive(slot, superseded string) error {
	if superseded == "" {
		return nil
	}
	rm := a.pkgRemover()
	if err := rm(superseded); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the earlier release %s could not be removed: %w", filepath.Base(superseded), err)
	}
	if serr := atomicfile.SyncDir(slot); serr != nil {
		return fmt.Errorf("the earlier release's removal is not yet durable: %w", serr)
	}
	return nil
}

func (a *App) convergeInterruptedHeldSlot(slot string, pkgs []string) (intended string, ok bool, cleanupErr error) {
	rec, exists, err := readHeldMark(slot)
	if err != nil || !exists || rec.SHA256 == "" || rec.Prior == nil {
		return "", false, nil
	}
	intended, superseded, matched, merr := matchInterruptedHeldPair(rec, pkgs)
	if merr != nil || !matched {
		return "", false, nil
	}
	cleanupErr = a.removeSupersededArchive(slot, superseded)
	if cleanupErr == nil {
		if cerr := clearPriorHeldMark(slot, rec); cerr != nil {
			logsink.Warn("plugins.error", "plugin dir %s: finalized hold mark update failed (%v)", slot, cerr)
		}
	}
	return intended, true, cleanupErr
}

func (a *App) removeHeldMarkBound(id, targetVersion, targetSHA256 string) (bool, error) {
	a.installMu.Lock()
	defer a.installMu.Unlock()

	a.slotsMu.Lock()
	defer a.slotsMu.Unlock()

	slot := filepath.Join("plugins", id)
	if _, err := os.Stat(slot); err != nil {
		return false, fmt.Errorf("plugins: %s is not installed", id)
	}
	rec, exists, err := readHeldMark(slot)
	if err != nil {
		return false, fmt.Errorf("plugins: %s is not started: the mark that holds it could not be read: %w", id, err)
	}
	if !exists {
		return false, nil
	}
	superseded, err := checkHeldStartBinding(id, slot, rec, targetVersion, targetSHA256)
	if err != nil {
		return false, err
	}

	if superseded != "" {
		if cerr := a.removeSupersededArchive(slot, superseded); cerr != nil {
			return false, fmt.Errorf("plugins: %s is not started: %w", id, cerr)
		}
	}
	if err := os.Remove(filepath.Join(slot, heldFile)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("plugins: %s is not started: the mark that holds it could not be removed: %w", id, err)
	}

	if serr := atomicfile.SyncDir(slot); serr != nil {
		logsink.Warn("plugins.error", "plugin %s: its Start is not yet durable (%v); after a power loss it would wait for Start again", id, serr)
	}
	return true, nil
}

func resolveHeldTarget(id, slot string, rec heldMarkRecord) (ver, sha string, requireBound bool, superseded string, err error) {
	pkgs, perr := slotPackageFiles(slot)
	if perr != nil || len(pkgs) == 0 {
		return "", "", false, "", fmt.Errorf("plugins: %s is not started: the package in its slot changed since it was held; refresh the page and press Start for the displayed release", id)
	}
	if len(pkgs) == 1 {
		diskSHA, derr := archiveSHA256(pkgs[0])
		if derr != nil {
			return "", "", false, "", fmt.Errorf("plugins: %s is not started: the package in its slot changed since it was held; refresh the page and press Start for the displayed release", id)
		}
		if diskSHA == rec.SHA256 {
			return rec.Version, rec.SHA256, rec.RequireBound, "", nil
		}
		if rec.Prior != nil && diskSHA == rec.Prior.SHA256 {
			return rec.Prior.Version, rec.Prior.SHA256, true, "", nil
		}
		return "", "", false, "", fmt.Errorf("plugins: %s is not started: the package in its slot changed since it was held; refresh the page and press Start for the displayed release", id)
	}
	_, sup, matched, merr := matchInterruptedHeldPair(rec, pkgs)
	if merr != nil || !matched {
		return "", "", false, "", fmt.Errorf("plugins: %s is not started: the package in its slot changed since it was held; refresh the page and press Start for the displayed release", id)
	}
	return rec.Version, rec.SHA256, true, sup, nil
}

func checkHeldStartBinding(id, slot string, rec heldMarkRecord, targetVersion, targetSHA256 string) (string, error) {
	if rec.SHA256 == "" {

		if targetSHA256 != "" {
			diskSHA, err := singleSlotArchiveSHA256(slot)
			if err != nil || diskSHA != targetSHA256 {
				return "", fmt.Errorf("plugins: %s is not started: the package in its slot changed since it was held; refresh the page and press Start for the displayed release", id)
			}
		}
		return "", nil
	}
	activeVer, activeSHA, requireBound, superseded, err := resolveHeldTarget(id, slot, rec)
	if err != nil {
		return "", err
	}
	if requireBound {
		if targetVersion == "" && targetSHA256 == "" {
			return "", fmt.Errorf("plugins: %s is not started: this slot holds %s and requires a release-bound Start; refresh the page and press Start for the displayed release", id, activeVer)
		}
		if activeVer != "" && targetVersion != activeVer {
			return "", fmt.Errorf("plugins: %s is not started: this slot holds %s, not %s; refresh the page and press Start for the displayed release", id, activeVer, targetVersion)
		}
		if targetSHA256 != activeSHA {
			return "", fmt.Errorf("plugins: %s is not started: this slot holds a different build than the Start request named; refresh the page and press Start for the displayed release", id)
		}
		return superseded, nil
	}
	if targetVersion != "" && activeVer != "" && targetVersion != activeVer {
		return "", fmt.Errorf("plugins: %s is not started: this slot holds %s, not %s; refresh the page and press Start for the displayed release", id, activeVer, targetVersion)
	}
	if targetSHA256 != "" && targetSHA256 != activeSHA {
		return "", fmt.Errorf("plugins: %s is not started: this slot holds a different build than the Start request named; refresh the page and press Start for the displayed release", id)
	}
	return superseded, nil
}
