package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginOwnersRejectsContradictoryStoredMetadata(t *testing.T) {
	st, err := NewForTest(filepath.Join(t.TempDir(), "owners.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	scope := PluginScope{PluginID: "id.aiii.plat"}
	if err := st.PluginKVPut(scope, "k", "keep-me", false, 16, 4096); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "data_platform_and_publisher",
			raw:  `{"initialized":true,"plugins":{"id.aiii.plat":{"data_platform":true,"data_publisher":"org.example"}}}`,
			want: "contradictory data owner",
		},
		{
			name: "data_platform_and_package_hash",
			raw:  `{"initialized":true,"plugins":{"id.aiii.plat":{"data_platform":true,"data_package_hash":"sha256:abc"}}}`,
			want: "contradictory data owner",
		},
		{
			name: "grant_platform_and_publisher",
			raw:  `{"initialized":true,"plugins":{"id.aiii.plat":{"grant_owner":{"tier":"T3","platform_release":true,"publisher_id":"org.example","grant_digest":"sha256:1"}}}}`,
			want: "contradictory grant owner",
		},
		{
			name: "standing_platform_and_publisher",
			raw:  `{"initialized":true,"plugins":{"id.aiii.plat":{"standing":{"op":{"tier":"T3","platform_release":true,"publisher_id":"org.example"}}}}}`,
			want: "contradictory standing owner",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st.mu.Lock()
			err := setRuntimeMeta(st.w(), pluginOwnersKey, tc.raw)
			st.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.PluginOwners(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PluginOwners() err = %v, want substring %q", err, tc.want)
			}
			if val, ok, err := st.PluginKVGet(scope, "k"); err != nil || !ok || val != "keep-me" {
				t.Fatalf("stored KV disturbed by integrity error: val=%q ok=%v err=%v", val, ok, err)
			}
		})
	}

	bad := &PluginOwnersBook{
		Initialized: true,
		Plugins: map[string]*PluginOwnerRecord{
			"id.aiii.plat": {DataPlatform: true, DataPublisher: "org.example"},
		},
	}
	if err := st.SetPluginOwners(bad); err == nil || !strings.Contains(err.Error(), "contradictory data owner") {
		t.Fatalf("SetPluginOwners(contradictory) err = %v, want contradictory data owner", err)
	}
}
