package dashboard

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestProvidersMessageCarriesWholeFileLoadErrorDistinctFromEmptyAndBroken(t *testing.T) {
	var mu sync.Mutex
	cur := ProviderDirectory{SkipSignInWithValidToken: true}

	s := New("127.0.0.1", 0, &WSHandler{
		GetProviders: func() ProviderDirectory {
			mu.Lock()
			defer mu.Unlock()
			return cur
		},
	})
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn := dialWS(t, addr)

	sendMsg(t, conn, ClientMessage{Type: "query", Query: "providers"})
	m := drainUntil(t, conn, "providers")
	if m.ProvidersError != "" || len(m.Providers) != 0 || len(m.BrokenProviders) != 0 {
		t.Fatalf("valid empty directory frame = %+v, want empty providers/broken/error", m)
	}

	mu.Lock()
	cur = ProviderDirectory{Error: "providers.json is invalid: unexpected EOF", SkipSignInWithValidToken: true}
	mu.Unlock()
	s.BroadcastProviders()
	m = drainUntil(t, conn, "providers")
	if m.ProvidersError != "providers.json is invalid: unexpected EOF" {
		t.Fatalf("whole-file failure providers_error = %q, want exact load error", m.ProvidersError)
	}
	if len(m.Providers) != 0 || len(m.BrokenProviders) != 0 {
		t.Fatalf("whole-file failure should carry 0 providers and 0 broken entries: %+v", m)
	}

	mu.Lock()
	cur = ProviderDirectory{
		Providers:                []ProviderInfo{{Name: "Primary"}},
		Broken:                   []BrokenProviderInfo{{Position: 1, SHA256: "aa", Name: "BrokenOne", Reason: "invalid url"}},
		SkipSignInWithValidToken: true,
	}
	mu.Unlock()
	s.BroadcastProviders()
	m = drainUntil(t, conn, "providers")
	if m.ProvidersError != "" || len(m.Providers) != 1 || len(m.BrokenProviders) != 1 || m.BrokenProviders[0].Name != "BrokenOne" {
		t.Fatalf("readable file with refused entry frame = %+v", m)
	}
}

func TestBroadcastProvidersSkipsDirectoryReadWithNoConnectedClients(t *testing.T) {
	var calls atomic.Int32
	s := New("127.0.0.1", 0, &WSHandler{
		GetProviders: func() ProviderDirectory {
			calls.Add(1)
			return ProviderDirectory{
				Providers:                []ProviderInfo{{Name: "Primary"}},
				SkipSignInWithValidToken: true,
			}
		},
	})
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())

	s.BroadcastProviders()
	if got := calls.Load(); got != 0 {
		t.Fatalf("BroadcastProviders called GetProviders %d time(s) with 0 connected clients, want 0", got)
	}
	var cachedCalls atomic.Int32
	s.BroadcastProviderDirectory(func() ProviderDirectory {
		cachedCalls.Add(1)
		return ProviderDirectory{
			Providers:                []ProviderInfo{{Name: "CachedPrimary"}},
			Local:                    &LocalModelState{Marked: 1, Unchecked: true},
			ProvidersUnchecked:       true,
			SkipSignInWithValidToken: true,
		}
	})
	if got := cachedCalls.Load(); got != 0 {
		t.Fatalf("BroadcastProviderDirectory called reader %d time(s) with 0 connected clients, want 0", got)
	}

	conn := dialWS(t, addr)
	waitForConns(t, s, 1)

	s.BroadcastProviders()
	m := drainUntil(t, conn, "providers")
	if got := calls.Load(); got != 1 {
		t.Fatalf("BroadcastProviders called GetProviders %d time(s) with 1 connected client, want 1", got)
	}
	if len(m.Providers) != 1 || m.Providers[0].Name != "Primary" {
		t.Fatalf("connected client providers broadcast = %+v, want Primary", m)
	}

	s.BroadcastProviderDirectory(func() ProviderDirectory {
		cachedCalls.Add(1)
		return ProviderDirectory{
			Providers:                []ProviderInfo{{Name: "CachedPrimary", StatusUnchanged: true}},
			Local:                    &LocalModelState{Marked: 1, Unchecked: true},
			ProvidersUnchecked:       true,
			SkipSignInWithValidToken: true,
		}
	})
	m = drainUntil(t, conn, "providers")
	if got := cachedCalls.Load(); got != 1 {
		t.Fatalf("BroadcastProviderDirectory called reader %d time(s) with 1 connected client, want 1", got)
	}
	if !m.ProvidersUnchecked || m.LocalModels == nil || !m.LocalModels.Unchecked || len(m.Providers) != 1 || m.Providers[0].Name != "CachedPrimary" || !m.Providers[0].StatusUnchanged {
		t.Fatalf("connected client BroadcastProviderDirectory frame = %+v, want unchecked CachedPrimary with StatusUnchanged=true", m)
	}
}
