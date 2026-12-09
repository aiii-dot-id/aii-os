package broker

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"

	"github.com/aiii-dot-id/aii-os/internal/memory"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

type Host struct {
	cfg Config

	instruments *memory.Facility
	counter     atomic.Uint64

	inflightReceipts atomic.Int64

	policyMu sync.RWMutex

	publishMu    sync.Mutex
	publishLocks map[string]*publicationLock
	policy       policySnapshot

	oauthMu  sync.Mutex
	oauthSrc map[string]*oauth.Source

	afterSnapshot func()

	fsWriteLook func(osRoot *os.Root, rel string) (fs.FileInfo, error)

	fsPublishLook func(osRoot *os.Root, rel string)

	fsPublishRename func(osRoot *os.Root, rel string)

	fsDeleteLook func(osRoot *os.Root, rel string)

	fsReadLook func(osRoot *os.Root, rel string)
}

func New(cfg Config) (*Host, error) {
	if cfg.Store == nil {
		return nil, errors.New("broker: refusing to build without a store — effects without host-authored receipts are the A3 hole")
	}
	instruments := memory.New(cfg.Store)
	if cfg.Meaning != nil {
		instruments.SetEmbedder(cfg.Meaning)
	}
	return &Host{cfg: cfg, instruments: instruments, policy: policySnapshot{grants: cfg.Grants, profiles: cfg.AuthProfiles, oauth: cfg.OAuthProviders}}, nil
}

func (h *Host) beforePublishRename(osRoot *os.Root, rel string) {
	if h.fsPublishRename != nil {
		h.fsPublishRename(osRoot, rel)
	}
}

func (h *Host) ReadsByMeaning() bool { return h.cfg.Meaning != nil }

func (h *Host) Bind(pluginID string, tier packagefmt.Tier, envelope []string) *Binding {
	return h.BindRelease(pluginID, tier, envelope, Release{})
}

type Release struct {
	Version     string
	PackageHash string
	PublisherID string
}

func (h *Host) BindRelease(pluginID string, tier packagefmt.Tier, envelope []string, release Release) *Binding {
	if h == nil {
		return nil
	}

	lifetime, cancel := context.WithCancel(context.Background())
	return &Binding{activationState: &activationState{host: h, pluginID: pluginID, tier: tier, envelope: envelope, release: release,
		activation: rand.Text(), lifetime: lifetime, cancel: cancel}}
}

type policySnapshot struct {
	oauth    map[string]oauth.Provider
	grants   map[string]Grant
	profiles map[string]AuthProfile
}

func (h *Host) ReplacePolicy(grants map[string]Grant, profiles map[string]AuthProfile, catalog ...map[string]oauth.Provider) {
	if h == nil {
		return
	}
	h.policyMu.Lock()
	providers := h.policy.oauth
	if len(catalog) > 0 {
		providers = catalog[0]
	}
	h.policy = policySnapshot{grants: grants, profiles: profiles, oauth: providers}
	h.oauthMu.Lock()
	h.oauthSrc = nil
	h.oauthMu.Unlock()
	h.policyMu.Unlock()
}

func (h *Host) snapshot() policySnapshot {
	h.policyMu.RLock()
	defer h.policyMu.RUnlock()
	return h.policy
}

func (s policySnapshot) grant(pluginID string) Grant { return s.grants[pluginID] }

func (s policySnapshot) grantFor(pluginID string, tier packagefmt.Tier, release Release) Grant {
	g := s.grant(pluginID)
	if !g.AppliesTo(tier, release.PublisherID, release.PackageHash) {
		return Grant{}
	}
	return g
}

func (b *Binding) grant(pol policySnapshot) Grant {
	return pol.grantFor(b.pluginID, b.tier, b.release)
}

type publicationLock struct {
	mu   sync.Mutex
	refs int
}

func (h *Host) publishLock(pluginID, root, rel string) func() {
	key := pluginID + "\x00" + root + "\x00" + rel
	h.publishMu.Lock()
	if h.publishLocks == nil {
		h.publishLocks = make(map[string]*publicationLock)
	}
	lock := h.publishLocks[key]
	if lock == nil {
		lock = &publicationLock{}
		h.publishLocks[key] = lock
	}
	lock.refs++
	h.publishMu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		h.publishMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(h.publishLocks, key)
		}
		h.publishMu.Unlock()
	}
}
