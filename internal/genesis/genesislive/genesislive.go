package genesislive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/sourceaddr"
)

const (
	GenesisURL   = "https://genesis.aiii.id"
	FirewallURL  = "https://firewall.aiii.id"
	BootstrapURL = "https://bootstrap.aiii.id"

	cacheTTL = time.Hour

	staleFloor = 24 * time.Hour
)

var (
	holderWait         = 60 * time.Second
	holderWaitWithCopy = 15 * time.Second

	pause = time.Sleep
)

type Artifacts struct {
	Ring0             []byte `json:"ring0"`
	RootKey           []byte `json:"root_key"`
	Ring5Bundle       []byte `json:"ring5_bundle"`
	Ring5PubkeyBundle []byte `json:"ring5_pubkey_bundle"`
	Ring5Manifest     []byte `json:"ring5_manifest"`
	BootstrapKey      []byte `json:"bootstrap_key"`
	BootstrapPacket   []byte `json:"bootstrap_packet"`
	Token             string `json:"token"`
}

var (
	once   sync.Once
	cached *Artifacts
	err    error
)

func Fetch() (*Artifacts, error) {
	once.Do(func() { cached, err = load() })
	return cached, err
}

func CachePath() string {
	if p := os.Getenv("AII_GENESIS_CACHE"); p != "" {
		return p
	}
	var places []string
	if dir, e := os.UserCacheDir(); e == nil {
		places = append(places, filepath.Join(dir, "aii-os"))
	}
	places = append(places, filepath.Join(os.TempDir(), "aii-os-"+accountTag()))
	for _, d := range places {
		if privateDir(d) {
			return filepath.Join(d, "genesis-live-v1.json")
		}
	}
	return ""
}

func load() (*Artifacts, error) {
	path := CachePath()
	if path == "" {
		return fetchAll(true)
	}
	if a := readCache(path); a != nil {
		return a, nil
	}

	older := readCacheOlderThanTTL(path)

	lock := path + ".lock"
	if !takeLock(lock) {
		limit := holderWait
		if older != nil {
			limit = holderWaitWithCopy
		}
		a, ended := waitForHolder(path, lock, limit)
		if a != nil {
			return a, nil
		}

		if ended && older != nil {
			fmt.Fprintf(os.Stderr, "genesislive: the platform did not answer the binary that asked; using the cached artifacts in %s\n", path)
			return older, nil
		}
	} else {
		defer func() { _ = os.Remove(lock) }()
	}
	if a := readCache(path); a != nil {
		return a, nil
	}

	a, e := fetchAll(older == nil)
	if e != nil {

		if b := readCache(path); b != nil {
			return b, nil
		}
		if older != nil {
			fmt.Fprintf(os.Stderr, "genesislive: %v — falling back to the cached artifacts in %s\n", e, path)
			return older, nil
		}
		return nil, e
	}
	writeCache(path, a)
	return a, nil
}

func takeLock(lock string) bool {
	if st, e := os.Stat(lock); e == nil && time.Since(st.ModTime()) > cacheTTL {
		_ = os.Remove(lock)
	}
	f, e := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if e != nil {
		return false
	}
	_ = f.Close()
	return true
}

func waitForHolder(path, lock string, limit time.Duration) (a *Artifacts, ended bool) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if a := readCache(path); a != nil {
			return a, true
		}
		if _, e := os.Lstat(lock); os.IsNotExist(e) {

			return readCache(path), true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil, false
}

func readCacheOlderThanTTL(path string) *Artifacts {
	return decodeCache(path, staleFloor)
}

func readCache(path string) *Artifacts {
	return decodeCache(path, cacheTTL)
}

func decodeCache(path string, maxAge time.Duration) *Artifacts {
	f, st, ok := openOwn(path)
	if !ok {
		return nil
	}
	defer func() { _ = f.Close() }()
	if time.Since(st.ModTime()) > maxAge {
		return nil
	}
	raw, e := io.ReadAll(io.LimitReader(f, 16<<20))
	if e != nil {
		return nil
	}
	var a Artifacts
	if json.Unmarshal(raw, &a) != nil || len(a.Ring0) == 0 || len(a.BootstrapPacket) == 0 {
		return nil
	}
	return &a
}

func writeCache(path string, a *Artifacts) {
	raw, e := json.Marshal(a)
	if e != nil {
		return
	}
	tmp, e := os.CreateTemp(filepath.Dir(path), ".aii-genesis-*")
	if e != nil {
		return
	}
	name := tmp.Name()
	if _, e = tmp.Write(raw); e == nil {
		e = tmp.Sync()
	}
	if e != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return
	}
	if e = tmp.Close(); e != nil {
		_ = os.Remove(name)
		return
	}

	if os.Rename(name, path) != nil {
		_ = os.Remove(name)
	}
}

func fetchAll(patient bool) (*Artifacts, error) {
	a := &Artifacts{}

	var from sourceaddr.Recorder
	ring0, token, e := get(seam, &from, GenesisURL+"/genesis/bundle", "", patient)
	if e != nil {
		return nil, e
	}
	a.Ring0, a.Token = ring0, token
	packet, done, e := packetClient(from.Addr())
	if e != nil {
		return nil, e
	}
	defer done()
	for _, step := range []struct {
		dst    *[]byte
		url    string
		token  string
		client *http.Client
	}{
		{&a.RootKey, GenesisURL + "/genesis/pubkey", "", seam},
		{&a.Ring5Bundle, FirewallURL + "/v1/ring5/bundle", "", seam},
		{&a.Ring5PubkeyBundle, FirewallURL + "/v1/ring5/pubkey.bundle", "", seam},
		{&a.Ring5Manifest, FirewallURL + "/v1/ring5/manifest", "", seam},
		{&a.BootstrapKey, BootstrapURL + "/bootstrap/pubkey.bundle", "", seam},
		{&a.BootstrapPacket, BootstrapURL + "/bootstrap", a.Token, packet},
	} {
		b, _, e := get(step.client, nil, step.url, step.token, patient)
		if e != nil {
			return nil, e
		}
		*step.dst = b
	}
	return a, nil
}

func packetClient(local netip.Addr) (client *http.Client, done func(), e error) {
	if !local.IsValid() {
		return seam, func() {}, nil
	}
	var dial func(ctx context.Context, network, addr string) (net.Conn, error)
	if t, ok := seam.Transport.(*http.Transport); ok {
		dial = t.DialContext
	}
	transport, e := sourceaddr.Transport(seam.Transport, dial, local)
	if e != nil {
		return nil, nil, fmt.Errorf("%s/bootstrap not asked for: %w", BootstrapURL, e)
	}
	bound := *seam
	bound.Transport = transport
	return &bound, transport.CloseIdleConnections, nil
}

func Get(url, token string) ([]byte, error) {
	b, _, e := get(seam, nil, url, token, true)
	return b, e
}

func get(client *http.Client, from *sourceaddr.Recorder, url, token string, patient bool) ([]byte, string, error) {

	attempts := 6
	if !patient {
		attempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			pause(time.Duration(attempt*attempt*2) * time.Second)
		}
		body, tok, status, e := attemptGet(client, from, url, token)
		switch {
		case errors.As(e, new(*sourceaddr.Error)):

			return nil, "", e
		case e != nil:
			lastErr = e
		case status == http.StatusOK:
			return body, tok, nil
		case status == http.StatusTooManyRequests || status >= 500:
			lastErr = fmt.Errorf("%s: HTTP %d", url, status)
		default:
			return nil, "", fmt.Errorf("%s: HTTP %d", url, status)
		}
	}
	return nil, "", lastErr
}

var seam = &http.Client{Timeout: 20 * time.Second, Transport: ownTransport(), CheckRedirect: refuseRedirect}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func ownTransport() http.RoundTripper {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		own := t.Clone()
		own.DialContext = sourceaddr.DialContext
		return own
	}
	return http.DefaultTransport
}

func attemptGet(client *http.Client, from *sourceaddr.Recorder, url, token string) (body []byte, tok string, status int, e error) {
	ctx := context.Background()
	if from != nil {
		ctx = from.Trace(ctx)
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if e != nil {
		return nil, "", 0, e
	}
	if token != "" {
		req.Header.Set("X-Genesis-Token", token)
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, "", 0, fmt.Errorf("%s: %w", url, e)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, "", resp.StatusCode, nil
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if e != nil {
		return nil, "", resp.StatusCode, e
	}
	return b, resp.Header.Get("X-Genesis-Token"), resp.StatusCode, nil
}
