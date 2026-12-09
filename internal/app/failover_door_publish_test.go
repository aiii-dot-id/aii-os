package app

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func TestOnlyPublishedProviderBytesAreToldToTheFailover(t *testing.T) {
	dir := t.TempDir()
	writeTestProviders(t, dir, harnessEntry)
	path := filepath.Join(dir, "providers.json")
	reg, err := loadExistingProvidersFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{}
	earlier := sha256.Sum256([]byte("an earlier publication"))
	a.failover.providers = earlier
	blocked := filepath.Join(dir, "a-file")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if published, err := a.publishProviders(filepath.Join(blocked, "providers.json"), reg); published || err == nil {
		t.Fatalf("rig: a save under a file was published (published=%v, err=%v)", published, err)
	}
	if a.failover.providers != earlier {
		t.Errorf("a save that did not publish changed what the failover was told: it holds %x, not the earlier publication's sum", a.failover.providers)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reg.Providers[0].DefaultModel = "m2"
	if published, err := a.publishProviders(path, reg); !published || err != nil {
		t.Fatalf("rig: the save was not published: published=%v, err=%v", published, err)
	}
	data, err := readExistingProvidersBytes(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == string(before) {
		t.Fatal("rig: the save published the bytes the file had")
	}
	if a.failover.providers != sha256.Sum256(data) {
		t.Errorf("the sum told is not the sum of the bytes published, as a reload reads them back")
	}
}
