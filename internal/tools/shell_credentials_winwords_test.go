package tools

import (
	"strings"
	"testing"
)

func TestACredentialStoreKeepsItsOwnWords(t *testing.T) {
	const file = `C:\Users\a\.netrc`
	said := map[string]string{
		"no list":            wallStoreNoList,
		"not labelled":       wallStoreNoLabel,
		"a link":             wallStoreLink,
		"an entry":           wallStoreEntry,
		"in a granted place": wallStoreInWritableFolder(file),
		"in a readable one":  wallStoreInReadableFolder(file),
	}
	for which, s := range said {
		low := strings.ToLower(s)
		if strings.Contains(low, "host") {
			t.Errorf("%s: a store's sentence names the host: %q", which, s)
		}
		if !strings.Contains(s, "the shell does not run") {
			t.Errorf("%s: the sentence does not say the shell does not run: %q", which, s)
		}
		if !strings.Contains(low, "credential") {
			t.Errorf("%s: the sentence does not say what the place is: %q", which, s)
		}
	}
	want := `the shell may write the folder that holds your credential file C:\Users\a\.netrc, so the wall cannot protect it, and the shell does not run until the file is moved or the folder is no longer granted`
	if got := wallStoreInWritableFolder(file); got != want {
		t.Errorf("the granted-folder sentence:\n got %q\nwant %q", got, want)
	}
}

func TestAStoreThatIsALinkIsNamedByBothNames(t *testing.T) {
	const listed, target = `C:\Users\a\.ssh`, `D:\keys`
	got := storeNamed(listed, target)
	if !strings.Contains(got, listed) || !strings.Contains(got, target) || !strings.HasPrefix(got, listed) {
		t.Errorf("a linked store is not named by both names, its listed one first: %q", got)
	}
	for _, same := range []string{listed, strings.ToUpper(listed), ""} {
		if got := storeNamed(listed, same); got != listed {
			t.Errorf("storeNamed(%q, %q) = %q, want the one name", listed, same, got)
		}
	}
}
