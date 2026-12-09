package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func keyProfileName(id, key string) string {
	name := strings.ToLower(id + "." + key)
	if profileNameRe.MatchString(name) {
		return name
	}
	sum := sha256.Sum256([]byte(id + "\x00" + key))
	return "plugin-" + hex.EncodeToString(sum[:8])
}

func outboundHosts(envelope []string) []string {
	var found []string
	for _, c := range envelope {
		if rest, ok := strings.CutPrefix(c, "net.outbound:"); ok {
			found = append(found, rest)
		}
	}
	return found
}

func signedOutboundHost(envelope []string) (string, int, error) {
	found := outboundHosts(envelope)
	if len(found) != 1 {
		return "", 0, fmt.Errorf("its package declares %d outbound hosts, not one, so the key's destination is not the package's own word — configure a profile in the config file", len(found))
	}
	return signedHostPort(found[0])
}

func signedHostPort(declared string) (string, int, error) {
	host, portText, err := splitHostPort(declared)
	if err != nil {
		return "", 0, fmt.Errorf("its declared outbound host %q is not host:port", declared)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("its declared outbound host %q has no single port", declared)
	}
	return host, port, nil
}

func (a *App) secretDecl(id, key string) (*pluginhost.ActivePlugin, error) {
	ap := a.activePlugin(id)
	if ap == nil {
		return nil, fmt.Errorf("no active plugin %q", id)
	}
	d := ap.Setting(key)
	if d == nil {
		return nil, fmt.Errorf("plugin %s declares no setting %q", id, key)
	}
	if d.Type != pluginhost.SettingSecret {
		return nil, fmt.Errorf("plugin %s's setting %q is a %s, not a secret", id, key, d.Type)
	}
	return ap, nil
}

func (a *App) keyView(c Config, ap *pluginhost.ActivePlugin, key string) (kept bool, host, why string) {
	h, port, err := signedOutboundHost(ap.Capabilities)
	if err != nil {
		return false, "", err.Error()
	}
	host = h + ":" + strconv.Itoa(port)
	dir, err := a.credentialsDir()
	if err != nil {
		return false, host, err.Error()
	}
	name := keyProfileName(ap.ID, key)
	p, ok := c.Plugins.AuthProfiles[name]
	return ok && samePath(p.SecretFile, filepath.Join(dir, name+".key")), host, ""
}

func (a *App) SetPluginSecret(id, key, secret string) error {
	return a.SetPluginSecretForSubject(id, key, secret, "")
}

func (a *App) SetPluginSecretForSubject(id, key, secret, expectSubject string) error {
	secret = strings.TrimSpace(secret)
	switch {
	case secret == "":
		return errors.New("paste the key; an empty key is not saved (Remove forgets one)")
	case len(secret) > broker.MaxCredentialBytes:
		return fmt.Errorf("a key of %d bytes is longer than a request header can carry (%d)", len(secret), broker.MaxCredentialBytes)
	case strings.ContainsAny(secret, "\r\n\x00"):
		return errors.New("the key spans more than one line; paste the key alone")
	}
	ap, err := a.secretDecl(id, key)
	if err != nil {
		return err
	}
	target, hasTarget := pluginTargetOf(ap)
	if expectSubject != "" {
		if !validPluginSubject(expectSubject) {
			return fmt.Errorf("invalid plugin subject %q", expectSubject)
		}
		if !hasTarget || target.Subject != expectSubject {
			return fmt.Errorf("plugin %s changed since this card was rendered (expected %s, active %s); refresh the Plugins page before saving", id, expectSubject, target.Subject)
		}
	}
	host, port, err := signedOutboundHost(ap.Capabilities)
	if err != nil {
		return fmt.Errorf("plugin %s cannot take a key here: %w", id, err)
	}
	dir, err := a.credentialsDir()
	if err != nil {
		return err
	}
	name := keyProfileName(id, key)
	path := filepath.Join(dir, name+".key")
	ownerPath := keyOwnerPath(dir, name)
	keyBytes := []byte(secret + "\n")
	ownerBytes, err := formatKeyOwnerMarker(id, keyBytes)
	if err != nil {
		return fmt.Errorf("prepare the key owner marker: %w", err)
	}
	checkOwnership := func(c Config) error {
		if existing, ok := c.Plugins.AuthProfiles[name]; ok && !samePath(existing.SecretFile, path) {
			return fmt.Errorf("a profile named %q already exists and is not the one this card keeps — it is edited in the config file", name)
		}
		ownerID, state, merr := verifyKeyOwnerMarker(dir, name, c)
		switch state {
		case keyOwnerError:
			return merr
		case keyOwnerVerified, keyOwnerMissingKey:
			if ownerID != id {
				return fmt.Errorf("a profile named %q is already owned by plugin %s", name, ownerID)
			}
		case keyOwnerMismatch:
			_, profileExists := c.Plugins.AuthProfiles[name]
			_, keyStatErr := os.Lstat(path)
			if keyStatErr != nil && !errors.Is(keyStatErr, os.ErrNotExist) {
				return fmt.Errorf("key file %s for profile %s could not be inspected: %w", path, name, keyStatErr)
			}
			if profileExists || keyStatErr == nil {
				return fmt.Errorf("a profile named %q already exists and its key file no longer matches the key this card kept — it is edited in the config file", name)
			}
		case keyOwnerAbsent:
			if info, keyStatErr := os.Lstat(path); keyStatErr == nil {
				if !info.Mode().IsRegular() {
					return fmt.Errorf("a non-regular entry already exists at %s for profile %q — it is edited in the config file", path, name)
				}
			} else if !errors.Is(keyStatErr, os.ErrNotExist) {
				return fmt.Errorf("key file %s for profile %s could not be inspected: %w", path, name, keyStatErr)
			}
		}
		return nil
	}
	orig := a.configSnapshot()
	if err := checkOwnership(orig); err != nil {
		return err
	}
	if a.beforePastedKeyStep != nil {
		a.beforePastedKeyStep("set_secret")
	}
	writeFile := a.writeKeyFile
	if writeFile == nil {
		writeFile = func(_ string, target string, data []byte) error {
			return oauth.WritePrivateFile(target, data)
		}
	}
	var prevKey, prevOwner []byte
	var hadPrevKey, hadPrevOwner bool
	restoreFile := func(target string, had bool, prev []byte, removeFn func(string) error) error {
		if had {
			return oauth.WritePrivateFile(target, prev)
		}
		if err := removeFn(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	restoreBoth := func() error {
		var rbErrs []error
		if rbErr := restoreFile(ownerPath, hadPrevOwner, prevOwner, os.Remove); rbErr != nil {
			rbErrs = append(rbErrs, fmt.Errorf("restore owner marker %s: %w", ownerPath, rbErr))
		}
		if rbErr := restoreFile(path, hadPrevKey, prevKey, atomicfile.Remove); rbErr != nil {
			rbErrs = append(rbErrs, fmt.Errorf("restore key file %s: %w", path, rbErr))
		}
		return errors.Join(rbErrs...)
	}
	hostPort := host + ":" + strconv.Itoa(port)
	var newGrant broker.Grant
	published := false
	err = func() error {
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		var curGrantOwner *store.GrantOwner
		if hasTarget {
			if verr := a.verifyRecordSubjectLocked(id, target.Subject); verr != nil {
				return verr
			}
			book, berr := a.loadOwnersBookLocked()
			if berr != nil {
				return fmt.Errorf("read plugin grant ownership: %w", berr)
			}
			if rec := book.Plugins[id]; rec != nil {
				curGrantOwner = rec.GrantOwner
			}
		}
		var perr error
		published, perr = a.commitConfigWithRollbackNoBroadcast(orig, func(c *Config) {
			profiles := make(map[string]broker.AuthProfile, len(c.Plugins.AuthProfiles)+1)
			for k, v := range c.Plugins.AuthProfiles {
				profiles[k] = v
			}
			profiles[name] = broker.AuthProfile{Scheme: "bearer", SecretFile: path, Host: host, Port: port}
			c.Plugins.AuthProfiles = profiles
			grants := copyGrants(c.Plugins.Grants)
			var g broker.Grant
			if !hasTarget || grantOwnerMatches(curGrantOwner, grants[id], target.Tier, target.PublisherID, target.PackageHash) {
				g = grants[id]
			}
			g.CredentialHandles = addOnce(g.CredentialHandles, name)
			g.Hosts = addOnce(g.Hosts, hostPort)
			grants[id] = g
			newGrant = g
			c.Plugins.Grants = grants
			c.Plugins.Settings = withSetting(c.Plugins.Settings, id, key, name)
		}, func() error {
			if err := checkOwnership(orig); err != nil {
				return err
			}
			if b, rerr := os.ReadFile(path); rerr == nil {
				prevKey, hadPrevKey = b, true
			} else if !errors.Is(rerr, os.ErrNotExist) {
				return fmt.Errorf("read existing key file %s before update: %w", path, rerr)
			}
			if b, rerr := os.ReadFile(ownerPath); rerr == nil {
				prevOwner, hadPrevOwner = b, true
			} else if !errors.Is(rerr, os.ErrNotExist) {
				return fmt.Errorf("read existing key owner marker %s before update: %w", ownerPath, rerr)
			}
			if err := writeFile("key", path, keyBytes); err != nil {
				if rbErr := restoreFile(path, hadPrevKey, prevKey, atomicfile.Remove); rbErr != nil {
					return fmt.Errorf("store the key: %w (rollback of key file %s also failed: %v)", err, path, rbErr)
				}
				return fmt.Errorf("store the key: %w", err)
			}
			if err := writeFile("owner", ownerPath, ownerBytes); err != nil {
				if rbErr := restoreBoth(); rbErr != nil {
					return fmt.Errorf("store the key owner marker: %w (rollback also failed: %v)", err, rbErr)
				}
				return fmt.Errorf("store the key owner marker: %w", err)
			}
			return nil
		}, restoreBoth, nil)
		if !published {
			return perr
		}
		if hasTarget {
			if oerr := a.commitGrantOwnerLocked(id, target, newGrant); oerr != nil {
				return errors.Join(perr, fmt.Errorf("persist plugin grant ownership: %w", oerr))
			}
		}
		return perr
	}()
	if published {
		a.profileChanged()
	}
	if err != nil {
		return err
	}
	logsink.Info("config.decision", "plugin %s: key for %s kept as profile %s, riding only to %s", id, key, name, hostPort)
	return nil
}

func (a *App) ClearPluginSecret(id, key string) error {
	return a.ClearPluginSecretForSubject(id, key, "")
}

func (a *App) ClearPluginSecretForSubject(id, key, expectSubject string) error {
	if id == "" || key == "" {
		return errors.New("plugin id and setting key are required")
	}
	ap := a.activePlugin(id)
	if expectSubject != "" {
		if !validPluginSubject(expectSubject) {
			return fmt.Errorf("invalid plugin subject %q", expectSubject)
		}
		curSub := pluginSubjectOf(ap)
		if ap == nil || curSub != expectSubject {
			return fmt.Errorf("plugin %s changed since this card was rendered (expected %s, active %s); refresh the Plugins page before removing this key", id, expectSubject, curSub)
		}
	}
	var decl *pluginhost.SettingDecl
	if ap != nil {
		decl = ap.Setting(key)
		if decl != nil && decl.Type != pluginhost.SettingSecret {
			return fmt.Errorf("plugin %s's setting %q is a %s, not a secret", id, key, decl.Type)
		}
	}
	dir, err := a.credentialsDir()
	if err != nil {
		return err
	}
	orig := a.configSnapshot()
	previous, _ := orig.Plugins.Settings[id][key].(string)
	name, path, ours := isExclusivelyOwnedPastedKey(orig, id, key, dir)
	if ours {
		ownerID, state, merr := verifyKeyOwnerMarker(dir, name, orig)
		switch state {
		case keyOwnerError:
			return merr
		case keyOwnerVerified, keyOwnerMissingKey:
			if ownerID != id {
				ours = false
			}
		case keyOwnerMismatch:
			ours = false
		case keyOwnerAbsent:
			if info, lerr := os.Lstat(path); lerr == nil && !info.Mode().IsRegular() {
				ours = false
			} else if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
				return fmt.Errorf("key file %s for profile %s could not be inspected: %w", path, name, lerr)
			}
		}
	}
	ours = ours && !profileReferencedByOtherSettingOnPlugin(ap, orig, id, key, name)
	if ap != nil && decl == nil && !ours && previous == "" {
		return fmt.Errorf("plugin %s declares no setting %q", id, key)
	}
	account := asksForAccount(decl)
	if !account && previous != "" {
		if prevProf, ok := orig.Plugins.AuthProfiles[previous]; ok && prevProf.Scheme == broker.SchemeOAuth2 {
			account = true
		}
	}
	var custody, rollback func() error
	if ours {
		custody, rollback = removeOwnedKeyCustody(dir, id, name, path, orig, a.removeKeyOwnerMarker)
	}
	var prevGrant, newGrant broker.Grant
	published := false
	err = func() error {
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		if expectSubject != "" {
			if verr := a.verifyRecordSubjectLocked(id, expectSubject); verr != nil {
				return verr
			}
		}
		var perr error
		published, perr = a.commitConfigWithRollbackNoBroadcast(orig, func(c *Config) {
			prevGrant = c.Plugins.Grants[id]
			c.Plugins.Settings = withSetting(c.Plugins.Settings, id, key, "")
			if ours {
				profiles := make(map[string]broker.AuthProfile, len(c.Plugins.AuthProfiles))
				for k, v := range c.Plugins.AuthProfiles {
					if k != name {
						profiles[k] = v
					}
				}
				if len(profiles) == 0 {
					profiles = nil
				}
				c.Plugins.AuthProfiles = profiles
				if _, ok := c.Plugins.Grants[id]; ok {
					grants := copyGrants(c.Plugins.Grants)
					g := grants[id]
					if g.CredentialHandles = removeAll(g.CredentialHandles, name); len(g.CredentialHandles) == 0 {
						g.CredentialHandles = nil
					}
					if grantEmpty(g) {
						delete(grants, id)
					} else {
						grants[id] = g
					}
					if len(grants) == 0 {
						grants = nil
					}
					c.Plugins.Grants = grants
				}
			}
			if account && previous != "" {
				releaseAccount(c, id, previous)
			}
			newGrant = c.Plugins.Grants[id]
		}, custody, rollback, nil)
		if !published {
			return perr
		}
		if oerr := a.recomputeBoundGrantDigestLocked(id, prevGrant, newGrant); oerr != nil {
			return errors.Join(perr, fmt.Errorf("persist plugin grant ownership: %w", oerr))
		}
		return perr
	}()
	if published {
		a.profileChanged()
	}
	if err != nil {
		return err
	}
	logsink.Info("config.decision", "plugin %s: key for %s forgotten", id, key)
	return nil
}

type ownedPastedKey struct {
	key  string
	keys []string
	name string
	path string
}

func profileReferencedByOtherSettingOnPlugin(ap *pluginhost.ActivePlugin, c Config, id, key, name string) bool {
	for otherKey, raw := range c.Plugins.Settings[id] {
		if otherKey == key {
			continue
		}
		if ap != nil {
			if d := ap.Setting(otherKey); d != nil && d.Type != pluginhost.SettingSecret {
				continue
			}
		}
		if s, ok := raw.(string); ok && s == name {
			return true
		}
	}
	return false
}

func settingsSelectingProfile(ap *pluginhost.ActivePlugin, c Config, id, primaryKey, name string) []string {
	if ap == nil {
		if primaryKey != "" {
			if s, ok := c.Plugins.Settings[id][primaryKey].(string); ok && s == name {
				return []string{primaryKey}
			}
		}
		return nil
	}
	var keys []string
	for k, raw := range c.Plugins.Settings[id] {
		s, ok := raw.(string)
		if !ok || s != name {
			continue
		}
		if d := ap.Setting(k); d == nil || d.Type != pluginhost.SettingSecret {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func keyOwnerPath(dir, name string) string {
	return filepath.Join(dir, name+".owner")
}

func formatKeyOwnerMarker(ownerID string, keyBytes []byte) ([]byte, error) {
	if !plainName(ownerID) {
		return nil, fmt.Errorf("invalid plugin owner id %q", ownerID)
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write(salt[:])
	h.Write(keyBytes)
	sum := h.Sum(nil)
	text := fmt.Sprintf("owner=%s\nsalt=%s\nkey_sha256=%s\n",
		ownerID, hex.EncodeToString(salt[:]), hex.EncodeToString(sum))
	return []byte(text), nil
}

type keyOwnerMarker struct {
	owner     string
	salt      []byte
	keySHA256 []byte
}

func readKeyOwnerMarker(dir, name string) (m keyOwnerMarker, present bool, err error) {
	p := keyOwnerPath(dir, name)
	fi, lerr := os.Lstat(p)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return keyOwnerMarker{}, false, nil
		}
		return keyOwnerMarker{}, false, fmt.Errorf("pasted key owner marker %s could not be read: %w", p, lerr)
	}
	if !fi.Mode().IsRegular() {
		return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s is not a regular file", p)
	}
	raw, rerr := os.ReadFile(p)
	if rerr != nil {
		return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s could not be read: %w", p, rerr)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || seen[k] {
			return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s is malformed", p)
		}
		seen[k] = true
		switch k {
		case "owner":
			if !plainName(v) {
				return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s holds invalid plugin id %q", p, v)
			}
			m.owner = v
		case "salt":
			b, herr := hex.DecodeString(v)
			if herr != nil || len(b) != 16 {
				return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s holds invalid salt", p)
			}
			m.salt = b
		case "key_sha256":
			b, herr := hex.DecodeString(v)
			if herr != nil || len(b) != sha256.Size {
				return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s holds invalid key digest", p)
			}
			m.keySHA256 = b
		default:
			return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s holds unknown field %q", p, k)
		}
	}
	if m.owner == "" || len(m.salt) != 16 || len(m.keySHA256) != sha256.Size {
		return keyOwnerMarker{}, true, fmt.Errorf("pasted key owner marker %s is incomplete", p)
	}
	return m, true, nil
}

func pluginReferencesProfile(c Config, id, name string) bool {
	for _, raw := range c.Plugins.Settings[id] {
		if s, ok := raw.(string); ok && s == name {
			return true
		}
	}
	for _, h := range c.Plugins.Grants[id].CredentialHandles {
		if h == name {
			return true
		}
	}
	return false
}

type keyOwnerState int

const (
	keyOwnerAbsent keyOwnerState = iota
	keyOwnerVerified
	keyOwnerMissingKey
	keyOwnerMismatch
	keyOwnerError
)

func verifyKeyOwnerMarker(dir, name string, c Config) (ownerID string, state keyOwnerState, err error) {
	m, present, merr := readKeyOwnerMarker(dir, name)
	if merr != nil {
		return "", keyOwnerError, merr
	}
	if !present {
		return "", keyOwnerAbsent, nil
	}
	if !pluginReferencesProfile(c, m.owner, name) {
		return m.owner, keyOwnerMismatch, nil
	}
	path := filepath.Join(dir, name+".key")

	info, lerr := os.Lstat(path)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return m.owner, keyOwnerMissingKey, nil
		}
		return "", keyOwnerError, fmt.Errorf("key file %s for profile %s could not be inspected: %w", path, name, lerr)
	}
	if !info.Mode().IsRegular() {
		return m.owner, keyOwnerMismatch, nil
	}
	keyBytes, kerr := os.ReadFile(path)
	if kerr != nil {
		if errors.Is(kerr, os.ErrNotExist) {
			return m.owner, keyOwnerMissingKey, nil
		}
		return "", keyOwnerError, fmt.Errorf("key file %s for profile %s could not be inspected: %w", path, name, kerr)
	}
	h := sha256.New()
	h.Write(m.salt)
	h.Write(keyBytes)
	if subtle.ConstantTimeCompare(h.Sum(nil), m.keySHA256) != 1 {
		return m.owner, keyOwnerMismatch, nil
	}
	return m.owner, keyOwnerVerified, nil
}

func scanKeyOwnerMarkers(c Config, dir string) (owners map[string]string, errs []string) {
	owners = map[string]string{}
	if dir == "" {
		return owners, nil
	}
	names := make([]string, 0, len(c.Plugins.AuthProfiles))
	for n := range c.Plugins.AuthProfiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, profName := range names {
		prof := c.Plugins.AuthProfiles[profName]
		path := filepath.Join(dir, profName+".key")
		if !samePath(prof.SecretFile, path) {
			continue
		}
		owner, state, err := verifyKeyOwnerMarker(dir, profName, c)
		switch state {
		case keyOwnerError:
			errs = append(errs, err.Error())
		case keyOwnerVerified, keyOwnerMissingKey:
			owners[profName] = owner
		case keyOwnerAbsent, keyOwnerMismatch:
		}
	}
	return owners, errs
}

func retainedKeyProfilesForPlugin(c Config, id, dir string, claimedOwned map[string]bool) (retained []string, inspectErrs []string) {
	if dir == "" {
		return nil, nil
	}
	referenced := map[string]bool{}
	for _, raw := range c.Plugins.Settings[id] {
		if s, ok := raw.(string); ok && s != "" {
			referenced[s] = true
		}
	}
	for _, h := range c.Plugins.Grants[id].CredentialHandles {
		if h != "" {
			referenced[h] = true
		}
	}
	names := make([]string, 0, len(c.Plugins.AuthProfiles))
	for n := range c.Plugins.AuthProfiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, profName := range names {
		if claimedOwned[profName] || !referenced[profName] {
			continue
		}
		prof := c.Plugins.AuthProfiles[profName]
		path := filepath.Join(dir, profName+".key")
		if !samePath(prof.SecretFile, path) {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			retained = append(retained, profName)
		} else if !errors.Is(err, os.ErrNotExist) {
			inspectErrs = append(inspectErrs, fmt.Sprintf("key file %s for profile %s could not be inspected: %v", path, profName, err))
		}
	}
	return retained, inspectErrs
}

func retainedUnownedKeyProfiles(c Config, dir string, claimedOwned, installed, pending map[string]bool) (retained []string, inspectErrs []string) {
	if dir == "" {
		return nil, nil
	}
	activeRefs := map[string]bool{}
	uninstalledRefs := map[string]bool{}
	for pid, vals := range c.Plugins.Settings {
		isActive := installed[pid] || pending[pid]
		for _, raw := range vals {
			if s, ok := raw.(string); ok && s != "" {
				if isActive {
					activeRefs[s] = true
				} else {
					uninstalledRefs[s] = true
				}
			}
		}
	}
	for pid, g := range c.Plugins.Grants {
		isActive := installed[pid] || pending[pid]
		for _, h := range g.CredentialHandles {
			if h != "" {
				if isActive {
					activeRefs[h] = true
				} else {
					uninstalledRefs[h] = true
				}
			}
		}
	}
	names := make([]string, 0, len(c.Plugins.AuthProfiles))
	for n := range c.Plugins.AuthProfiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, profName := range names {
		if claimedOwned[profName] || activeRefs[profName] || !uninstalledRefs[profName] {
			continue
		}
		prof := c.Plugins.AuthProfiles[profName]
		path := filepath.Join(dir, profName+".key")
		if !samePath(prof.SecretFile, path) {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			retained = append(retained, profName)
		} else if !errors.Is(err, os.ErrNotExist) {
			inspectErrs = append(inspectErrs, fmt.Sprintf("key file %s for profile %s could not be inspected: %v", path, profName, err))
		}
	}
	return retained, inspectErrs
}

func profileReferencedElsewhere(c Config, id, name string) bool {
	for otherID, vals := range c.Plugins.Settings {
		if otherID == id {
			continue
		}
		for _, raw := range vals {
			if s, ok := raw.(string); ok && s == name {
				return true
			}
		}
	}
	for otherID, g := range c.Plugins.Grants {
		if otherID == id {
			continue
		}
		for _, h := range g.CredentialHandles {
			if h == name {
				return true
			}
		}
	}
	return false
}

func secretFileReferencedByOtherProfile(c Config, name, path string) bool {
	for otherName, otherProf := range c.Plugins.AuthProfiles {
		if otherName == name {
			if sameCredentialFile(otherProf.ClientSecretFile, path) {
				return true
			}
			continue
		}
		if sameCredentialFile(otherProf.SecretFile, path) || sameCredentialFile(otherProf.ClientSecretFile, path) {
			return true
		}
	}
	return false
}

func isExclusivelyOwnedPastedKey(c Config, id, key, dir string) (name, path string, ok bool) {
	name = keyProfileName(id, key)
	path = filepath.Join(dir, name+".key")
	prof, exists := c.Plugins.AuthProfiles[name]
	if !exists || !samePath(prof.SecretFile, path) {
		return name, path, false
	}
	if profileReferencedElsewhere(c, id, name) {
		return name, path, false
	}
	if secretFileReferencedByOtherProfile(c, name, path) {
		return name, path, false
	}
	return name, path, true
}

func isEstablishedSecretSelection(ap *pluginhost.ActivePlugin, c Config, id, key, val, dir string) bool {
	if val == "" {
		return false
	}
	prof, isProfile := c.Plugins.AuthProfiles[val]
	if !isProfile {
		return false
	}
	if ap != nil {
		d := ap.Setting(key)
		return d != nil && d.Type == pluginhost.SettingSecret
	}
	name := keyProfileName(id, key)
	return val == name && samePath(prof.SecretFile, filepath.Join(dir, name+".key"))
}

func (a *App) ownedPastedKeysFor(c Config, id string) (out []ownedPastedKey, inspectErrs []string, err error) {
	if id == "" {
		return nil, nil, nil
	}
	dir, err := a.credentialsDir()
	if err != nil {
		return nil, nil, err
	}
	return ownedPastedKeysForWithDir(c, dir, a.activePlugin(id), id)
}

func ownedPastedKeysForWithDir(c Config, dir string, ap *pluginhost.ActivePlugin, id string) (out []ownedPastedKey, inspectErrs []string, err error) {
	if id == "" || dir == "" {
		return nil, nil, nil
	}
	seen := map[string]bool{}

	canonicalKeyFor := func(profName string) string {
		for k, raw := range c.Plugins.Settings[id] {
			if s, ok := raw.(string); ok && s == profName && keyProfileName(id, k) == profName {
				return k
			}
		}
		return ""
	}

	profileNames := make([]string, 0, len(c.Plugins.AuthProfiles))
	for n := range c.Plugins.AuthProfiles {
		profileNames = append(profileNames, n)
	}
	sort.Strings(profileNames)
	markerPresent := map[string]bool{}
	for _, profName := range profileNames {
		prof := c.Plugins.AuthProfiles[profName]
		path := filepath.Join(dir, profName+".key")
		if !samePath(prof.SecretFile, path) {
			continue
		}
		ownerID, state, merr := verifyKeyOwnerMarker(dir, profName, c)
		switch state {
		case keyOwnerError:
			markerPresent[profName] = true
			if pluginReferencesProfile(c, id, profName) {
				inspectErrs = append(inspectErrs, merr.Error())
			}
			continue
		case keyOwnerMismatch:
			markerPresent[profName] = true
			continue
		case keyOwnerAbsent:
			continue
		case keyOwnerVerified, keyOwnerMissingKey:
			markerPresent[profName] = true
		}
		if ownerID != id {
			continue
		}
		if profileReferencedElsewhere(c, id, profName) || secretFileReferencedByOtherProfile(c, profName, path) {
			continue
		}
		primaryKey := canonicalKeyFor(profName)
		seen[profName] = true
		out = append(out, ownedPastedKey{
			key:  primaryKey,
			keys: settingsSelectingProfile(ap, c, id, primaryKey, profName),
			name: profName,
			path: path,
		})
	}

	for key, raw := range c.Plugins.Settings[id] {
		val, ok := raw.(string)
		if !ok || val == "" {
			continue
		}
		name, path, ours := isExclusivelyOwnedPastedKey(c, id, key, dir)
		if !ours || val != name || seen[name] || markerPresent[name] {
			continue
		}
		if info, serr := os.Lstat(path); serr != nil {
			if !errors.Is(serr, os.ErrNotExist) {
				inspectErrs = append(inspectErrs, fmt.Sprintf("key file %s for profile %s could not be inspected: %v", path, name, serr))
			}
			continue
		} else if !info.Mode().IsRegular() {
			continue
		}
		seen[name] = true
		out = append(out, ownedPastedKey{
			key:  key,
			keys: settingsSelectingProfile(ap, c, id, key, name),
			name: name,
			path: path,
		})
	}

	if ap != nil {
		for _, decl := range ap.Settings {
			if decl.Type != pluginhost.SettingSecret {
				continue
			}
			name, path, ours := isExclusivelyOwnedPastedKey(c, id, decl.Key, dir)
			if !ours || seen[name] || markerPresent[name] {
				continue
			}
			keys := settingsSelectingProfile(ap, c, id, decl.Key, name)
			if len(keys) == 0 {
				continue
			}
			if info, serr := os.Lstat(path); serr != nil {
				if !errors.Is(serr, os.ErrNotExist) {
					inspectErrs = append(inspectErrs, fmt.Sprintf("key file %s for profile %s could not be inspected: %v", path, name, serr))
				}
				continue
			} else if !info.Mode().IsRegular() {
				continue
			}
			seen[name] = true
			out = append(out, ownedPastedKey{
				key:  decl.Key,
				keys: keys,
				name: name,
				path: path,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, inspectErrs, nil
}

func removeOwnedKeyCustody(dir, id, name, path string, cfg Config, removeOwner func(string) error) (custody func() error, rollback func() error) {
	if removeOwner == nil {
		removeOwner = os.Remove
	}
	ownerPath := keyOwnerPath(dir, name)
	var savedOwner []byte
	custody = func() error {
		ownerID, state, merr := verifyKeyOwnerMarker(dir, name, cfg)
		switch state {
		case keyOwnerError:
			return merr
		case keyOwnerMismatch:
			return fmt.Errorf("key file %s for %s no longer matches the key this card kept; preserving replacement", path, name)
		case keyOwnerVerified, keyOwnerMissingKey:
			if ownerID != id {
				return fmt.Errorf("key file %s for %s is owned by plugin %s; preserving replacement", path, name, ownerID)
			}
			if b, rerr := os.ReadFile(ownerPath); rerr == nil {
				savedOwner = b
			} else if !errors.Is(rerr, os.ErrNotExist) {
				return fmt.Errorf("read pasted key owner marker %s before removal: %w", ownerPath, rerr)
			}
		case keyOwnerAbsent:
			if info, lerr := os.Lstat(path); lerr == nil {
				if !info.Mode().IsRegular() {
					return fmt.Errorf("key file %s for %s is not a regular file; preserving replacement", path, name)
				}
				if kb, rerr := os.ReadFile(path); rerr == nil {
					m, ferr := formatKeyOwnerMarker(id, kb)
					if ferr != nil {
						return fmt.Errorf("prepare rollback ownership marker for legacy key %s before removal: %w", name, ferr)
					}
					savedOwner = m
				} else if !errors.Is(rerr, os.ErrNotExist) {
					return fmt.Errorf("read legacy key file %s before removal: %w", path, rerr)
				}
			} else if !errors.Is(lerr, os.ErrNotExist) {
				return fmt.Errorf("inspect legacy key file %s before removal: %w", path, lerr)
			}
		}
		if err := atomicfile.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("could not remove pasted key file %s for %s (ownership retained for retry): %w", path, name, err)
		}
		if err := removeOwner(ownerPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("could not remove pasted key owner marker %s for %s: %w", ownerPath, name, err)
		}
		return nil
	}
	rollback = func() error {
		if len(savedOwner) == 0 {
			return nil
		}
		if err := oauth.WritePrivateFile(ownerPath, savedOwner); err != nil {
			return fmt.Errorf("restore ownership marker %s for retry: %w", ownerPath, err)
		}
		return nil
	}
	return custody, rollback
}

func (a *App) RemovePluginPastedKeys(id string) error {
	if !plainName(id) {
		return fmt.Errorf("plugins: refusing to remove pasted keys for %q — not a plain plugin id", id)
	}
	if _, safe := a.SafeMode(); safe {
		return errors.New("plugins: pasted keys cannot be removed in SAFE mode")
	}
	if a.store != nil {
		if _, frozen := a.store.Frozen(); frozen {
			return errors.New("plugins: pasted keys cannot be removed in SAFE mode")
		}
	}
	dir, err := a.credentialsDir()
	if err != nil {
		return err
	}
	seenInspect := map[string]bool{}
	var allInspectErrs []string
	addInspectErrs := func(errs []string) {
		for _, e := range errs {
			if e == "" || seenInspect[e] {
				continue
			}
			seenInspect[e] = true
			allInspectErrs = append(allInspectErrs, e)
		}
	}
	orig := a.configSnapshot()
	owned, inspectErrs, err := a.ownedPastedKeysFor(orig, id)
	if err != nil {
		return err
	}
	addInspectErrs(inspectErrs)
	ownedNames := map[string]bool{}
	for _, k := range owned {
		ownedNames[k.name] = true
	}
	ap := a.activePlugin(id)
	type manualSelection struct {
		key     string
		profile string
	}
	var manualSelections []manualSelection
	for key, raw := range orig.Plugins.Settings[id] {
		val, ok := raw.(string)
		if !ok || val == "" || ownedNames[val] {
			continue
		}
		if isEstablishedSecretSelection(ap, orig, id, key, val, dir) {
			manualSelections = append(manualSelections, manualSelection{key: key, profile: val})
		}
	}
	sort.Slice(manualSelections, func(i, j int) bool { return manualSelections[i].key < manualSelections[j].key })

	if len(owned) == 0 && len(manualSelections) == 0 {
		retained, rInspectErrs := retainedKeyProfilesForPlugin(orig, id, dir, nil)
		addInspectErrs(rInspectErrs)
		if len(allInspectErrs) > 0 {
			a.pluginsChanged()
			return fmt.Errorf("plugins: pasted keys for %s could not be inspected: %s", id, strings.Join(allInspectErrs, "; "))
		}
		if len(retained) > 0 {
			a.pluginsChanged()
			return fmt.Errorf("plugins: %s still references unattributed or shared key profile(s) on disk under %s (%s) that cannot be removed automatically; inspect or remove them in config.json and credentials/profiles",
				id, dir, strings.Join(retained, ", "))
		}
		said := fmt.Sprintf("%s had no pasted keys kept here; nothing was removed.", id)
		a.storedRemoved.Store(&said)
		a.pluginsChanged()
		return nil
	}

	var removedOwned []ownedPastedKey
	var rmErrs []error
	for i, k := range owned {
		cur := orig
		keyToDrop := k
		if i > 0 {
			cur = a.configSnapshot()
			rechecked, recInspectErrs, rerr := a.ownedPastedKeysFor(cur, id)
			addInspectErrs(recInspectErrs)
			if rerr != nil {
				rmErrs = append(rmErrs, rerr)
				break
			}
			stillOwned := false
			for _, rk := range rechecked {
				if rk.name == k.name && rk.key == k.key && samePath(rk.path, k.path) {
					stillOwned = true
					keyToDrop = rk
					break
				}
			}
			if !stillOwned {
				continue
			}
		}
		if a.beforePastedKeyStep != nil {
			a.beforePastedKeyStep("owned")
		}
		err := a.commitOwnedPastedKeyDrop(dir, id, cur, keyToDrop)
		if err != nil {
			rmErrs = append(rmErrs, err)
			if errors.Is(err, errConfigMoved) {
				break
			}
			continue
		}
		removedOwned = append(removedOwned, keyToDrop)
	}

	var unselectedManual int
	if len(manualSelections) > 0 && (len(rmErrs) == 0 || !errors.Is(errors.Join(rmErrs...), errConfigMoved)) {
		if a.beforePastedKeyStep != nil {
			a.beforePastedKeyStep("after_owned")
		}
		cur := a.configSnapshot()
		var toUnselect []manualSelection
		for _, ms := range manualSelections {
			if val, ok := cur.Plugins.Settings[id][ms.key].(string); ok && val == ms.profile {
				if _, isProfile := cur.Plugins.AuthProfiles[val]; isProfile {
					toUnselect = append(toUnselect, ms)
				}
			}
		}
		if len(toUnselect) > 0 {
			if a.beforePastedKeyStep != nil {
				a.beforePastedKeyStep("manual")
			}
			if err := a.commitConfig(cur, func(c *Config) {
				for _, ms := range toUnselect {
					c.Plugins.Settings = withSetting(c.Plugins.Settings, id, ms.key, "")
				}
			}, nil, nil); err != nil {
				rmErrs = append(rmErrs, err)
			} else {
				unselectedManual = len(toUnselect)
			}
		}
	}

	after := a.configSnapshot()
	_, postInspectErrs := retainedKeyProfilesForPlugin(after, id, dir, nil)
	addInspectErrs(postInspectErrs)
	if len(allInspectErrs) > 0 {
		rmErrs = append(rmErrs, fmt.Errorf("plugins: pasted keys for %s could not be inspected: %s", id, strings.Join(allInspectErrs, "; ")))
	}
	if len(rmErrs) > 0 {
		if len(removedOwned) > 0 || unselectedManual > 0 {
			keyWord := "pasted keys"
			if len(removedOwned) == 1 {
				keyWord = "pasted key"
			}
			said := fmt.Sprintf("Removed %d %s kept for %s", len(removedOwned), keyWord, id)
			if unselectedManual > 0 {
				said += fmt.Sprintf(" and unselected %d manually configured profile reference(s)", unselectedManual)
			}
			said += ", but remaining key cleanup/inspection failed."
			a.storedRemoved.Store(&said)
			logsink.Warn("catalog.end", "%s (%v)", said, errors.Join(rmErrs...))
			a.pluginsChanged()
			return fmt.Errorf("%s %w", said, errors.Join(rmErrs...))
		}
		a.pluginsChanged()
		return errors.Join(rmErrs...)
	}

	keyWord := "pasted keys"
	if len(removedOwned) == 1 {
		keyWord = "pasted key"
	}
	said := fmt.Sprintf("Removed %d %s kept for %s.", len(removedOwned), keyWord, id)
	if unselectedManual > 0 {
		said += fmt.Sprintf(" Unselected %d manually configured profile reference(s) without removing their profiles or files.", unselectedManual)
	}
	a.storedRemoved.Store(&said)
	logsink.Info("catalog.end", "%s", said)
	a.pluginsChanged()
	return nil
}

func (a *App) commitOwnedPastedKeyDrop(dir, id string, cur Config, keyToDrop ownedPastedKey) error {
	custody, rollback := removeOwnedKeyCustody(dir, id, keyToDrop.name, keyToDrop.path, cur, a.removeKeyOwnerMarker)
	var newGrant broker.Grant
	published := false
	err := func() error {
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		var perr error
		published, perr = a.commitConfigWithRollbackNoBroadcast(cur, func(c *Config) {
			profiles := make(map[string]broker.AuthProfile, len(c.Plugins.AuthProfiles))
			for name, v := range c.Plugins.AuthProfiles {
				if name != keyToDrop.name {
					profiles[name] = v
				}
			}
			if len(profiles) == 0 {
				profiles = nil
			}
			c.Plugins.AuthProfiles = profiles

			grants := copyGrants(c.Plugins.Grants)
			g := grants[id]
			for _, sk := range keyToDrop.keys {
				c.Plugins.Settings = withSetting(c.Plugins.Settings, id, sk, "")
			}
			if g.CredentialHandles = removeAll(g.CredentialHandles, keyToDrop.name); len(g.CredentialHandles) == 0 {
				g.CredentialHandles = nil
			}
			if grantEmpty(g) {
				delete(grants, id)
			} else {
				grants[id] = g
			}
			if len(grants) == 0 {
				grants = nil
			}
			c.Plugins.Grants = grants
			newGrant = c.Plugins.Grants[id]
		}, custody, rollback, nil)
		if !published {
			return perr
		}
		if oerr := a.recomputeBoundGrantDigestLocked(id, cur.Plugins.Grants[id], newGrant); oerr != nil {
			return errors.Join(perr, fmt.Errorf("persist plugin grant ownership: %w", oerr))
		}
		return perr
	}()
	if published {
		a.profileChanged()
	}
	return err
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return false
	}
	if aa == bb {
		return true
	}
	return firewall.ResolveSlot(aa) == firewall.ResolveSlot(bb)
}

func sameCredentialFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if samePath(a, b) {
		return true
	}
	if ra, err1 := filepath.EvalSymlinks(a); err1 == nil {
		if rb, err2 := filepath.EvalSymlinks(b); err2 == nil && samePath(ra, rb) {
			return true
		}
	}
	if ia, err1 := os.Stat(a); err1 == nil {
		if ib, err2 := os.Stat(b); err2 == nil && os.SameFile(ia, ib) {
			return true
		}
	}
	return false
}

func copyGrants(in map[string]broker.Grant) map[string]broker.Grant {
	out := make(map[string]broker.Grant, len(in)+1)
	for k, v := range in {
		v.CredentialHandles = append([]string(nil), v.CredentialHandles...)
		v.Hosts = append([]string(nil), v.Hosts...)
		out[k] = v
	}
	return out
}

func addOnce(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func removeAll(list []string, v string) []string {
	out := list[:0:0]
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

func withSetting(in map[string]map[string]any, id, key, v string) map[string]map[string]any {
	out := make(map[string]map[string]any, len(in)+1)
	for pid, vals := range in {
		copied := make(map[string]any, len(vals)+1)
		for k, val := range vals {
			copied[k] = val
		}
		out[pid] = copied
	}
	if v == "" {
		if vals := out[id]; vals != nil {
			delete(vals, key)
			if len(vals) == 0 {
				delete(out, id)
			}
		}
	} else {
		if out[id] == nil {
			out[id] = map[string]any{}
		}
		out[id][key] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
