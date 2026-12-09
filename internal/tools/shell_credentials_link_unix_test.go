//go:build (darwin && !ios) || (linux && !android)

package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const linkRefusalSaid = "the shell did not run: the credential location %s is a link to %s, and the shell may change the folder that link is in, so one command could remove or rename the link and the next could read %s. To fix it, put a real folder at %s in place of the link"

const (
	linkNoOtherCure   = "."
	linkGrantCure     = ", or stop granting the shell the folder %s."
	linkCureWithdrawn = "out of the folders the shell can read"
)

const linkRefusalKind = storeCause("link-the-shell-could-remove")

func linkRefusalWant(link, target string) string {
	return linkRefusalStem(link, target) + linkNoOtherCure
}

func linkRefusalStem(link, target string) string {
	return fmt.Sprintf(linkRefusalSaid, link, target, target, link)
}

func linkRefusalGrantWant(link, target, grant string) string {
	return linkRefusalStem(link, target) + fmt.Sprintf(linkGrantCure, grant)
}

func TestStoreRefusalKindALinkTheShellCouldRemove(t *testing.T) {
	storesToldFresh(t)
	log := logsink.CaptureForTest(t)
	link, target, elsewhere := "/h/.config/gcloud", "/h/vault/deep/gcloud-real", "/h/other/place"
	e := &storeRefusal{cause: linkRefusalKind, data: link + "\x00" + target}
	want := linkRefusalWant(link, target)
	if got := e.Error(); got != want {
		t.Errorf("N22 KIND: the identity's refusal for the kind %q is %q, want %q", linkRefusalKind, got, want)
	}
	if got := e.told(); got != want {
		t.Errorf("N22 KIND: the operator's line for the kind %q is %q, want the sentence whole with its own opening: %q", linkRefusalKind, got, want)
	}
	if strings.HasPrefix(e.told(), storeRefusalSaid) {
		t.Errorf("N22 KIND: the operator's line opens with the other kinds' opening (%q), which is not true of a store that was identified", storeRefusalSaid)
	}
	tellStoreRefusal(e)
	tellStoreRefusal(fmt.Errorf("refused: %w", &storeRefusal{cause: linkRefusalKind, data: link + "\x00" + target}))
	tellStoreRefusal(&storeRefusal{cause: linkRefusalKind, data: link + "\x00" + elsewhere})
	tellStoreRefusal(&storeRefusal{cause: linkRefusalKind, data: link + "\x00" + elsewhere})
	once, again := logged(log, want), logged(log, linkRefusalWant(link, elsewhere))
	t.Logf("N31_ROW KIND told: the sentence for (link, target) said %d times after two tellings; for (link, another target) %d times after two tellings", once, again)
	if once != 1 || again != 1 {
		t.Errorf("N22 KIND: the operator must be told once for a link and its target, and once more when the link leads elsewhere: %d and %d", once, again)
	}
}

const linkAboveSaid = "the shell did not run: the folder %[1]s, on the way to the credential location %[2]s, is a link to %[3]s, and the shell may change the folder that link is in, so one command could remove or rename the link and the next could read %[4]s. To fix it, put a real folder at %[1]s in place of the link"

func linkAboveWant(link, store, leadsTo, storeLies string) string {
	return fmt.Sprintf(linkAboveSaid, link, store, leadsTo, storeLies) + linkNoOtherCure
}

func linkAboveGrantWant(link, store, leadsTo, storeLies, grant string) string {
	return fmt.Sprintf(linkAboveSaid, link, store, leadsTo, storeLies) + fmt.Sprintf(linkGrantCure, grant)
}

func TestStoreLinkRefusalSaysOnlyACureThatCanBeDone(t *testing.T) {
	link, target, grant := "/h/.config/gcloud", "/h/vault/deep/gcloud-real", "/h"
	above, store, leads, lies := "/h/.config", "/h/.config/gcloud", "/h/dot/config", "/h/dot/config/gcloud"
	for _, c := range []struct {
		id   string
		data []string
		want string
	}{
		{"1 the first form, no grant shows the link's folder", []string{link, target}, linkRefusalWant(link, target)},
		{"2 the first form, a grant shows the link's folder", []string{link, target, grant}, linkRefusalGrantWant(link, target, grant)},
		{"3 the second form, no grant shows the link's folder", []string{above, store, leads, lies}, linkAboveWant(above, store, leads, lies)},
		{"4 the second form, a grant shows the link's folder", []string{above, store, leads, lies, grant}, linkAboveGrantWant(above, store, leads, lies, grant)},
	} {
		e := &storeRefusal{cause: linkRefusalKind, data: strings.Join(c.data, "\x00")}
		res := shellWallRefusal(e)
		t.Logf("N22_ROW CURE %s: code=%s the identity reads=%q", c.id, res.ReasonCode, strings.ReplaceAll(res.Error+res.Output, "\x00", "<NUL>"))
		if got := e.Error(); got != c.want {
			t.Errorf("N22 CURE %s: the refusal is\n got: %q\nwant: %q", c.id, got, c.want)
		}
		if got := e.told(); got != c.want {
			t.Errorf("N22 CURE %s: the operator's line is\n got: %q\nwant: %q", c.id, got, c.want)
		}
		if res.Error != c.want || res.Output != "" || res.ReasonCode != linkRefusalCode {
			t.Errorf("N22 CURE %s: the identity must read the sentence and nothing else, under %s\n got: %q (output %q, code %s)\nwant: %q", c.id, linkRefusalCode, res.Error, res.Output, res.ReasonCode, c.want)
		}
		if strings.Contains(e.Error(), linkCureWithdrawn) {
			t.Errorf("N22 CURE %s: the refusal says the withdrawn cure (%q), which cannot be carried out: %q", c.id, linkCureWithdrawn, e.Error())
		}
	}
}

const linkRefusalCode = "SHELL_CREDENTIAL_LOCATION_LINK"

func linkRefusalOf(l storeLink) *storeRefusal {
	if chooses, ok := any(l).(interface{ refusal() *storeRefusal }); ok {
		return chooses.refusal()
	}
	return storeLinkRefusal(l.at, l.target)
}

func TestStoreLinkRefusalFormIsChosenByWhereTheLinkStands(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(names ...string) string { return filepath.Join(append([]string{root}, names...)...) }
	dir := func(path string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to, name string) {
		t.Helper()
		dir(filepath.Dir(name))
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
	}

	dir(at("one", "vault", "gcloud-real"))
	link(at("one", "vault", "gcloud-real"), at("one", ".config", "gcloud"))

	dir(at("two", "dot", "config", "gcloud"))
	link(at("two", "dot", "config"), at("two", ".config"))

	dir(at("three", "dot", "local", "share", "keyrings"))
	link(at("three", "dot", "local"), at("three", ".local"))

	dir(at("four", "vault", "gcloud-real"))
	link(at("four", "vault", "gcloud-real"), at("four", "mid"))
	link(at("four", "mid"), at("four", ".config", "gcloud"))
	for _, c := range []struct {
		id, store string
		want      []string
	}{
		{"1 the store is the link", at("one", ".config", "gcloud"), []string{
			linkRefusalWant(at("one", ".config", "gcloud"), at("one", "vault", "gcloud-real")),
		}},
		{"2 the folder above the store is the link", at("two", ".config", "gcloud"), []string{
			linkAboveWant(at("two", ".config"), at("two", ".config", "gcloud"), at("two", "dot", "config"), at("two", "dot", "config", "gcloud")),
		}},
		{"3 the folder two above the store is the link", at("three", ".local", "share", "keyrings"), []string{
			linkAboveWant(at("three", ".local"), at("three", ".local", "share", "keyrings"), at("three", "dot", "local"), at("three", "dot", "local", "share", "keyrings")),
		}},
		{"4 the store is a link to a link", at("four", ".config", "gcloud"), []string{
			linkRefusalWant(at("four", ".config", "gcloud"), at("four", "vault", "gcloud-real")),
			linkAboveWant(at("four", "mid"), at("four", ".config", "gcloud"), at("four", "vault", "gcloud-real"), at("four", "vault", "gcloud-real")),
		}},
	} {
		final, there, links, err := walkStorePath(c.store)
		if err != nil || !there {
			t.Fatalf("FIXTURE %s: the walk of the store's name: final=%q there=%t err=%v", c.id, final, there, err)
		}
		if len(links) != len(c.want) {
			t.Fatalf("FIXTURE %s: the walk met %d links, want %d: %+v", c.id, len(links), len(c.want), links)
		}
		for i, l := range links {
			got := linkRefusalOf(l).Error()
			form := "neither"
			switch {
			case strings.Contains(got, "on the way to the credential location"):
				form = "second"
			case strings.Contains(got, "the credential location "+l.at+" is a link"):
				form = "first"
			}
			t.Logf("N22_ROW FORM %s, link %d of %d: form=%s said=%q", c.id, i+1, len(links), form, strings.ReplaceAll(got, root, "$R"))
			if got != c.want[i] {
				t.Errorf("N22 FORM %s, link %d: the refusal is\n got: %q\nwant: %q", c.id, i+1, strings.ReplaceAll(got, root, "$R"), strings.ReplaceAll(c.want[i], root, "$R"))
			}
		}
	}
}

func TestTheShellToolSaysALinkRefusalBareWithItsOwnCode(t *testing.T) {
	const wallOpening = "the shell did not run: on this system it runs only behind the operating system's wall, and the wall could not be built: "
	link, target := "/h/.config/gcloud", "/h/vault/deep/gcloud-real"
	first := &storeRefusal{cause: linkRefusalKind, data: link + "\x00" + target}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dot", "config", "gcloud"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "dot", "config"), filepath.Join(root, ".config")); err != nil {
		t.Fatal(err)
	}
	_, _, above, err := walkStorePath(filepath.Join(root, ".config", "gcloud"))
	if err != nil || len(above) != 1 {
		t.Fatalf("FIXTURE: the walk of a store under a linked folder: links=%+v err=%v", above, err)
	}
	for _, c := range []struct {
		id    string
		cause error
		want  string
	}{
		{"the first form", first, linkRefusalWant(link, target)},
		{"the first form, wrapped by a caller", fmt.Errorf("the plan: %w", first), linkRefusalWant(link, target)},
		{"a folder above the store is the link", linkRefusalOf(above[0]), ""},
	} {
		if c.want == "" {

			c.want = c.cause.Error()
		}
		res := shellWallRefusal(c.cause)
		t.Logf("N22_ROW SAID %s: refused=%t code=%s the identity reads=%q", c.id, res.Refused, res.ReasonCode, strings.ReplaceAll(res.Error+res.Output, root, "$R"))
		if !res.Refused || res.Error != c.want || res.Output != "" {
			t.Errorf("N22 SAID %s: the identity must read the sentence and nothing else\n got: %q (output %q, refused=%t)\nwant: %q", c.id, res.Error, res.Output, res.Refused, c.want)
		}
		if res.ReasonCode != linkRefusalCode {
			t.Errorf("N22 SAID %s: the reason code is %q, want %q", c.id, res.ReasonCode, linkRefusalCode)
		}
		if n := strings.Count(res.Error, "the shell did not run"); n != 1 {
			t.Errorf("N22 SAID %s: the opening is said %d times, want once: %q", c.id, n, res.Error)
		}
		if strings.Contains(res.Error, "the wall could not be built") {
			t.Errorf("N22 SAID %s: the refusal says the wall could not be built, and nothing was tried: %q", c.id, res.Error)
		}
	}

	for _, e := range []*storeRefusal{
		{cause: storeHoldsIdentity, data: "/h/.config"},
		{cause: storeNoAccount, data: "65534", err: errors.New("user: unknown userid 65534")},
		{cause: storeOtherAccount, data: "65534"},
		{cause: storeNoHome, data: "65534"},
		{cause: storeOverrideNotAbsolute, data: "GNUPGHOME"},
		{cause: storeNotAbsolute, data: "relative/store"},
		{cause: storeNotIdentified, data: "/h/.config/gcloud"},
		{cause: storeNotIdentified, data: "/h/.config/gcloud", err: errors.New("lstat /h/.config/gcloud: permission denied")},
		{cause: storeUnclassified},
	} {
		res := shellWallRefusal(e)
		t.Logf("N22_ROW KIND %s: code=%s the identity reads=%q", e.cause, res.ReasonCode, res.Error+res.Output)
		if !res.Refused || res.Error != wallOpening+e.Error() || res.ReasonCode != "SHELL_WALL_UNAVAILABLE" {
			t.Errorf("N22 KIND %s: this kind's refusal is not r7's to change: refused=%t code=%q\n got: %q\nwant: %q", e.cause, res.Refused, res.ReasonCode, res.Error, wallOpening+e.Error())
		}
	}
}
