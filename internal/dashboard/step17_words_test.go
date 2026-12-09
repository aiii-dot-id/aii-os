package dashboard

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStep17TheRootReplacesRecoveryWordsAreTheRuledOnes(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ row, got, want string }{
		{"A7 (row 19)", rootMismatchRecovery(dir), "move this certificate aside to a file whose name begins dashboard-ca.crt.replaced- if it can."},
		{"A8 (row 14)", rootCertUnreadableRecovery(dir), "While the certificate cannot be read, the dashboard will not start and mints nothing."},
		{"A9 (row 15)", rootKeyUnreadableRecovery(dir), "Until the key can be read, the dashboard keeps serving its current certificate only while that certificate and its key work for this computer, it chains to the root in place, and neither the certificate nor the root expires within "},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("%s: the recovery does not say %q:\n%s", c.row, c.want, c.got)
		}
	}

	cert, key := filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key")
	for path, body := range map[string]string{cert: "the old certificate", key: "the old key"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("FIXTURE: %v", err)
		}
	}
	_, err := rootAfterFailedReplace(cert, key, []byte("the old certificate"), []byte("the old key"), true,
		errors.New("the replace failed for the test"), []error{errors.New("a write-back error for the test")})
	want := "the local root found before the replace is in place again, but writing it back reported an error, so it is not proven to survive a crash. This warning alone does not require another replace. If a later start reports a new root, install it on each device that connects"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("A6 (row 16): the put-back that reported an error does not say %q: %v", want, err)
	}

	err = rootNameIsPlainFile(dir, "certificate")
	want = "; nothing was replaced. To run a replace, put an ordinary file at that name (for a link, a copy of the file it leads to), then run the command again"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("A10 (row 20): a root name that is a folder is not refused with %q: %v", want, err)
	}
}
