package broker

import (
	"context"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"net"
	"net/http"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/memory"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type Config struct {
	Interactions interaction.Reader

	Store *store.Store

	Later func(job func()) bool

	MaxInflightReceipts int

	Voice VoiceObserver

	Embed Embedder

	Meaning memory.Embedder

	InSAFE func() bool

	Grants map[string]Grant

	AuthProfiles   map[string]AuthProfile
	OAuthProviders map[string]oauth.Provider

	ProfilesDir string

	ObserveFetch func(url string)

	Guard func(ctx context.Context, rawURL string) error

	OwnListener func(ip net.IP, port int) bool

	Transport http.RoundTripper

	MaxResponseBytes int
	MaxRequestBytes  int
	MaxStreamBytes   int
	MaxFilesBytes    int

	SlowStorageCall time.Duration

	Sandbox         Sandbox
	MaxKVKeyBytes   int
	MaxKVValueBytes int
	MaxKVKeys       int
	MaxKVTotalBytes int

	MaxMemoryTextBytes int
	MaxMemories        int

	ReplacedMemoryWindow func() time.Duration
}

func (c Config) maxResponseBytes() int {
	if c.MaxResponseBytes > 0 {
		return c.MaxResponseBytes
	}
	return DefaultMaxResponseBytes
}

func (c *Config) maxRequestBytes() int {
	if c.MaxRequestBytes > 0 {
		return c.MaxRequestBytes
	}
	return DefaultMaxRequestBytes
}

func (c *Config) maxStreamBytes() int {
	if c.MaxStreamBytes > 0 {
		return c.MaxStreamBytes
	}
	return DefaultMaxStreamBytes
}

func (c Config) maxKVKeyBytes() int {
	if c.MaxKVKeyBytes > 0 {
		return c.MaxKVKeyBytes
	}
	return DefaultMaxKVKeyBytes
}

func (c Config) maxKVValueBytes() int {
	if c.MaxKVValueBytes > 0 {
		return c.MaxKVValueBytes
	}
	return DefaultMaxKVValueBytes
}

func (c Config) maxKVKeys() int {
	if c.MaxKVKeys > 0 {
		return c.MaxKVKeys
	}
	return DefaultMaxKVKeys
}

func (c Config) maxKVTotalBytes() int {
	if c.MaxKVTotalBytes > 0 {
		return c.MaxKVTotalBytes
	}
	return DefaultMaxKVTotalBytes
}
