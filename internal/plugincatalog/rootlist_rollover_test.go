package plugincatalog

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
)

func makePrepublishedCatalogList(t *testing.T, tStart, tAct, tEnd time.Time) (*packagetest.Role, *packagetest.Role, *rootlist.List) {
	t.Helper()
	prev, err := packagetest.NewRole("aiii_platform_release_cat_prev_k1", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	prev.Env.CreatedAt = tStart.UTC().Format(time.RFC3339)
	prev.Env.NotBefore = tStart.UTC().Format(time.RFC3339)
	prev.Env.ExpiresAt = tEnd.UTC().Format(time.RFC3339)

	next, err := packagetest.NewRole("aiii_platform_release_cat_next_k2", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	next.Env.CreatedAt = tStart.UTC().Format(time.RFC3339)
	next.Env.NotBefore = tAct.UTC().Format(time.RFC3339)
	next.Env.ExpiresAt = tEnd.Add(365 * 24 * time.Hour).UTC().Format(time.RFC3339)

	prevBytes, err := json.Marshal(prev.Env)
	if err != nil {
		t.Fatal(err)
	}
	nextBytes, err := json.Marshal(next.Env)
	if err != nil {
		t.Fatal(err)
	}
	endorsement, err := prev.Sign(rootlist.ArtifactKindEndorsement, next.Env)
	if err != nil {
		t.Fatalf("endorse next: %v", err)
	}
	list, err := rootlist.Parse(packagetest.KeyTypePlatformRelease, []rootlist.Entry{
		{Envelope: prevBytes},
		{Envelope: nextBytes, Endorsement: endorsement},
	})
	if err != nil {
		t.Fatalf("rootlist.Parse: %v", err)
	}
	return prev, next, list
}

func TestCatalogRootListRolloverBeforeAndAtActivation(t *testing.T) {
	tStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tAct := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	tEnd := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	tBefore := tAct.Add(-time.Second)

	prev, next, list := makePrepublishedCatalogList(t, tStart, tAct, tEnd)
	prevDir := t.TempDir()
	nextDir := t.TempDir()
	cat := hostCatalog()
	writeSignedCatalog(t, prevDir, cat, prev)
	writeSignedCatalog(t, nextDir, cat, next)

	line := OwnLine()
	prevMD, err := os.ReadFile(filepath.Join(prevDir, CatalogFileFor(line)))
	if err != nil {
		t.Fatal(err)
	}
	prevSig, err := os.ReadFile(filepath.Join(prevDir, CatalogFileFor(line)+".sig"))
	if err != nil {
		t.Fatal(err)
	}
	nextMD, err := os.ReadFile(filepath.Join(nextDir, CatalogFileFor(line)))
	if err != nil {
		t.Fatal(err)
	}
	nextSig, err := os.ReadFile(filepath.Join(nextDir, CatalogFileFor(line)+".sig"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ParseCatalogForLineWithList(prevMD, prevSig, list, line, tBefore); err != nil {
		t.Fatalf("ParseCatalogForLineWithList(prev) at tAct-1s failed: %v", err)
	}
	if _, err := ParseCatalogForLineWithList(nextMD, nextSig, list, line, tBefore); err == nil {
		t.Fatal("ParseCatalogForLineWithList(next) before activation must fail")
	}

	if _, err := ParseCatalogForLineWithList(nextMD, nextSig, list, line, tAct); err != nil {
		t.Fatalf("ParseCatalogForLineWithList(next) at tAct failed: %v", err)
	}
	if _, err := ParseCatalogForLineWithList(prevMD, prevSig, list, line, tAct); err == nil {
		t.Fatal("ParseCatalogForLineWithList(prev) after retirement must fail")
	}

	clock := tBefore
	var c Catalog
	c.now = func() time.Time { return clock }
	c.OpenWithRootList(prevDir, "", list, nil)
	if c.Current() == nil {
		_, refusal := c.State()
		t.Fatalf("OpenWithRootList refused valid predecessor checkout before tAct: %s", refusal)
	}
	if _, err := c.FetchLine(context.Background(), line); err != nil {
		t.Fatalf("FetchLine(prev) before tAct failed: %v", err)
	}

	var premature Catalog
	premature.now = func() time.Time { return tBefore }
	premature.OpenWithRootList(nextDir, "", list, nil)
	if premature.Current() != nil {
		t.Fatal("OpenWithRootList accepted premature successor checkout before tAct")
	}

	servedMD, servedSig := prevMD, prevSig
	var remote Catalog
	remote.now = func() time.Time { return clock }
	remote.fetch = func(ctx context.Context, url string, max int64) ([]byte, error) {
		if filepath.Ext(url) == ".sig" {
			return servedSig, nil
		}
		return servedMD, nil
	}
	remote.OpenWithRootList("", t.TempDir(), list, func() string { return "https://catalog.example.test/" + CatalogFileFor(line) })
	if err := remote.Refresh(context.Background()); err != nil || remote.Current() == nil {
		t.Fatalf("Refresh(prev) before tAct failed: %v", err)
	}
	servedMD, servedSig = nextMD, nextSig
	if err := remote.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh accepted premature successor before tAct")
	}
	clock = tAct
	if err := remote.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh(next) at tAct failed: %v", err)
	}
	servedMD, servedSig = prevMD, prevSig
	if err := remote.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh accepted retired predecessor at tAct")
	}
}

func TestCatalogExplicitPinRefusesAfterExpiryAndRetainsPriorIndex(t *testing.T) {
	tStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tExp := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	pin, err := packagetest.NewRole("aiii_platform_release_expiring_pin_k1", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	pin.Env.CreatedAt = tStart.Format(time.RFC3339)
	pin.Env.NotBefore = tStart.Format(time.RFC3339)
	pin.Env.ExpiresAt = tExp.Format(time.RFC3339)

	line := OwnLine()
	cat1 := hostCatalog()
	cat1.Generated = "2026-05-01T00:00:00Z"
	cat1.Plugins[0].Version = "1.0.0"
	dir1 := t.TempDir()
	writeSignedCatalog(t, dir1, cat1, pin)
	md1, err := os.ReadFile(filepath.Join(dir1, CatalogFileFor(line)))
	if err != nil {
		t.Fatal(err)
	}
	sig1, err := os.ReadFile(filepath.Join(dir1, CatalogFileFor(line)+".sig"))
	if err != nil {
		t.Fatal(err)
	}

	cat2 := hostCatalog()
	cat2.Generated = "2026-06-02T00:00:00Z"
	cat2.Plugins[0].Version = "2.0.0"
	dir2 := t.TempDir()
	writeSignedCatalog(t, dir2, cat2, pin)
	md2, err := os.ReadFile(filepath.Join(dir2, CatalogFileFor(line)))
	if err != nil {
		t.Fatal(err)
	}
	sig2, err := os.ReadFile(filepath.Join(dir2, CatalogFileFor(line)+".sig"))
	if err != nil {
		t.Fatal(err)
	}

	clock := tExp.Add(-time.Minute)
	servedMD, servedSig := md1, sig1
	var c Catalog
	c.now = func() time.Time { return clock }
	c.fetch = func(ctx context.Context, url string, max int64) ([]byte, error) {
		if filepath.Ext(url) == ".sig" {
			return servedSig, nil
		}
		return servedMD, nil
	}
	c.Open("", t.TempDir(), pin.Env, func() string { return "https://catalog.example.test/" + CatalogFileFor(line) })

	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh before pin expiry failed: %v", err)
	}
	if cur := c.Current(); cur == nil || cur.Plugins[0].Version != "1.0.0" {
		t.Fatalf("expected v1.0.0 held after pre-expiry refresh, got %+v", cur)
	}

	clock = tExp.Add(time.Minute)
	servedMD, servedSig = md2, sig2
	if err := c.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh adopted a newly fetched catalog after explicit pin expiry")
	}
	if cur := c.Current(); cur == nil || cur.Plugins[0].Version != "1.0.0" {
		t.Fatalf("expected previously accepted v1.0.0 retained after post-expiry refusal, got %+v", cur)
	}
}

func TestCatalogExplicitPinRefusesValidWindowWrongDomainRoot(t *testing.T) {
	wrongDomain, err := packagetest.NewRole("aiii_plugin_reviewer_wrong_domain_k1", packagetest.KeyTypeReviewer)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeSignedCatalog(t, dir, hostCatalog(), wrongDomain)
	line := OwnLine()
	md, err := os.ReadFile(filepath.Join(dir, CatalogFileFor(line)))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(filepath.Join(dir, CatalogFileFor(line)+".sig"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCatalogForLine(md, sig, wrongDomain.Env, line); err == nil {
		t.Fatal("ParseCatalogForLine accepted a valid-window wrong-domain ROOT-profile pin")
	}
	var c Catalog
	c.Open(dir, "", wrongDomain.Env, nil)
	if c.Current() != nil {
		t.Fatal("Catalog.Open accepted a valid-window wrong-domain ROOT-profile pin")
	}
}
