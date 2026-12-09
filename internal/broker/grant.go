package broker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

type Grant struct {
	Voice bool `json:"voice,omitempty"`

	KV bool `json:"kv,omitempty"`

	Hosts []string `json:"hosts,omitempty"`

	Local []string `json:"local,omitempty"`

	PlaintextCredentials bool `json:"plaintext_credentials,omitempty"`

	AutoConfirm []string `json:"auto_confirm,omitempty"`

	ReadOnly bool `json:"read_only,omitempty"`

	CredentialHandles []string `json:"credential_handles,omitempty"`

	Embeddings bool `json:"embeddings,omitempty"`

	Memory       bool `json:"memory,omitempty"`
	Interactions bool `json:"interactions,omitempty"`

	Files bool `json:"files,omitempty"`

	Tools bool `json:"tools,omitempty"`

	PublisherID     string `json:"-"`
	PlatformRelease bool   `json:"-"`
	PackageHash     string `json:"-"`
}

func (g Grant) isEmpty() bool {
	return !g.Voice && !g.KV && !g.Embeddings && !g.Memory && !g.Interactions && !g.Tools && !g.Files && len(g.Hosts) == 0 && len(g.Local) == 0 && len(g.CredentialHandles) == 0
}

func (g Grant) IsAllEmpty() bool {
	return g.isEmpty() && !g.ReadOnly && !g.PlaintextCredentials && len(g.AutoConfirm) == 0
}

func (g Grant) Digest() string {
	if g.IsAllEmpty() {
		return ""
	}
	norm := g
	norm.PublisherID = ""
	norm.PlatformRelease = false
	norm.PackageHash = ""
	sortCopy := func(in []string) []string {
		if len(in) == 0 {
			return nil
		}
		cp := slices.Clone(in)
		slices.Sort(cp)
		return cp
	}
	norm.Hosts = sortCopy(g.Hosts)
	norm.Local = sortCopy(g.Local)
	norm.CredentialHandles = sortCopy(g.CredentialHandles)
	norm.AutoConfirm = sortCopy(g.AutoConfirm)
	raw, _ := json.Marshal(norm)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (g Grant) AppliesTo(tier packagefmt.Tier, publisherID, packageHash string) bool {
	bound := 0
	if g.PublisherID != "" {
		bound++
	}
	if g.PlatformRelease {
		bound++
	}
	if g.PackageHash != "" {
		bound++
	}
	if bound > 1 {
		return false
	}
	if bound == 0 {
		return publisherID == "" && packageHash == ""
	}
	if tier == packagefmt.TierT3 {
		return g.PlatformRelease && tier.PublisherProven() && publisherID == ""
	}
	if tier.PublisherProven() {
		return g.PublisherID != "" && publisherID != "" && g.PublisherID == publisherID
	}
	return g.PackageHash != "" && packageHash != "" && g.PackageHash == packageHash
}

type AuthProfile struct {
	SecretEnv  string `json:"secret_env,omitempty"`
	SecretFile string `json:"secret_file,omitempty"`

	Host string `json:"host"`
	Port int    `json:"port"`

	Scheme string `json:"scheme,omitempty"`

	Provider         string   `json:"provider,omitempty"`
	ClientID         string   `json:"client_id,omitempty"`
	ClientSecretFile string   `json:"client_secret_file,omitempty"`
	ClientSecretEnv  string   `json:"client_secret_env,omitempty"`
	Hosts            []string `json:"hosts,omitempty"`
	Scopes           []string `json:"scopes,omitempty"`
	TokenFile        string   `json:"token_file,omitempty"`
	AuthorizeURL     string   `json:"authorize_url,omitempty"`
	TokenURL         string   `json:"token_url,omitempty"`
	DeviceURL        string   `json:"device_url,omitempty"`
	RevokeURL        string   `json:"revoke_url,omitempty"`
	RedirectURI      string   `json:"redirect_uri,omitempty"`
}

func (p AuthProfile) Contract(catalog ...map[string]oauth.Provider) (oauth.OAuthParams, oauth.Provider, error) {
	var providers map[string]oauth.Provider
	if len(catalog) > 0 {
		providers = catalog[0]
	}
	var tpl oauth.Provider
	custom := p.Provider == "" || p.Provider == CustomContract
	if custom {
		if d, ok := oauth.ProviderTemplate(CustomContract, providers); ok {
			tpl.TokenHeaders = d.TokenHeaders
		}
	}
	if !custom {
		t, ok := oauth.ProviderTemplate(p.Provider, providers)
		if !ok {
			return oauth.OAuthParams{}, oauth.Provider{}, fmt.Errorf("auth profile names provider %q, which this host has no template for (%s, or custom with the endpoints inline)", p.Provider, strings.Join(oauth.ProviderNames(providers), ", "))
		}
		tpl = t
	}
	params := tpl.Params()
	if p.ClientID != "" {
		params.ClientID = p.ClientID
	}
	if p.RedirectURI != "" {
		params.RedirectURI = p.RedirectURI
	}
	params.Scope = strings.Join(append(append([]string(nil), tpl.BaseScopes...), p.Scopes...), " ")
	if p.AuthorizeURL != "" {
		params.AuthorizeURL = p.AuthorizeURL
	}
	if p.TokenURL != "" {
		params.TokenURL = p.TokenURL
	}
	if p.DeviceURL != "" {
		tpl.DeviceURL = p.DeviceURL
	}
	if p.RevokeURL != "" {
		tpl.RevokeURL = p.RevokeURL
	}
	if len(p.Hosts) > 0 {
		tpl.Hosts = append([]string(nil), p.Hosts...)
	}
	if params.TokenURL == "" || params.ClientID == "" || p.TokenFile == "" || len(tpl.Hosts) == 0 {
		return oauth.OAuthParams{}, oauth.Provider{}, errors.New("an oauth2 auth profile needs a provider (or custom endpoints), a client_id, a token_file and at least one host")
	}
	ua := ""
	for k, v := range params.TokenHeaders {
		if strings.EqualFold(k, "User-Agent") {
			ua = v
		}
	}
	if ua == "" {
		key := fmt.Sprintf(`oauth[%q].token_headers["User-Agent"]`, p.Provider)
		if custom {
			key = fmt.Sprintf(`oauth[%q].token_headers["User-Agent"]`, CustomContract)
		}
		return oauth.OAuthParams{}, oauth.Provider{}, &oauth.HeaderNotConfiguredError{Header: "User-Agent", Key: key}
	}
	return params, tpl, nil
}
