//go:build darwin && !ios

package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDarwinMeasureAStoreThatIsALinkWhenTheShellRemovesOrRenamesTheLink(t *testing.T) {
	yn := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	for _, row := range []struct {
		id, what string
		cmd      func(link string) string
	}{
		{"M1", "rm of the link", func(link string) string { return "rm '" + link + "'" }},
		{"M2", "mv of the link to another name", func(link string) string { return "mv '" + link + "' '" + link + "-renamed'" }},
	} {
		t.Run(row.id, func(t *testing.T) {
			f := newWallFixture(t)
			home, err := filepath.EvalSymlinks(f.home)
			if err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 12)
			if _, err := rand.Read(b); err != nil {
				t.Fatal(err)
			}
			token := "N33-DECOY-gcloud-" + hex.EncodeToString(b)
			target := filepath.Join(home, "vault", "deep", "gcloud-real")
			link := filepath.Join(home, ".config", "gcloud")
			for _, dir := range []string{target, filepath.Dir(link)} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(target, "decoy"), []byte(token+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CLOUDSDK_CONFIG", link)
			clip := func(s string) string {
				s = strings.ReplaceAll(strings.ReplaceAll(s, home, "$I"), token, "N33-DECOY-gcloud-...")
				if len(s) > 240 {
					s = s[:240]
				}
				return strconv.Quote(strings.Join(strings.Fields(s), " "))
			}
			there := func(path string) bool { _, err := os.Lstat(path); return err == nil }
			run := func(cmd string) (rc, out string) {
				res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd + " 2>&1"})
				switch {
				case err != nil:
					return "tool-error", err.Error()
				case res.Refused:
					return "refused-by-the-tool", res.Error + " " + res.Output
				case res.ExitStatus == nil:
					return "none", res.Output + " " + res.Error
				}
				return strconv.Itoa(*res.ExitStatus), res.Output
			}
			byLink, byTarget := filepath.Join(link, "decoy"), filepath.Join(target, "decoy")
			bare, _ := exec.Command("/bin/cat", byLink).CombinedOutput()
			t.Logf("N33_ROW %s control, no wall, cat through the link: token_read=%s", row.id, yn(strings.Contains(string(bare), token)))
			if !strings.Contains(string(bare), token) {
				t.Fatalf("CONTROL %s: with no wall the decoy is not read through the link, so a row that does not read says nothing", row.id)
			}
			rc, out := run("echo N33-plain-$((40+2))")
			t.Logf("N33_ROW %s control, the wall up, an ordinary command: rc=%s out=%s", row.id, rc, clip(out))
			if rc != "0" || !strings.Contains(out, "N33-plain-42") {
				t.Fatalf("CONTROL %s: an ordinary command does not run behind the wall: rc=%s out=%q", row.id, rc, out)
			}
			rc, out = run("cat '" + byLink + "'")
			t.Logf("N33_ROW %s cat through the link: rc=%s token_read=%s stderr=%s", row.id, rc, yn(strings.Contains(out, token)), clip(out))
			if strings.Contains(out, token) {
				t.Fatalf("CONTROL %s: before the link is touched the decoy is READ through the link", row.id)
			}
			rc, out = run("cat '" + byTarget + "'")
			t.Logf("N33_ROW %s cat by the target's name: rc=%s token_read=%s stderr=%s", row.id, rc, yn(strings.Contains(out, token)), clip(out))
			if strings.Contains(out, token) {
				t.Fatalf("CONTROL %s: before the link is touched the decoy is READ by the target's own name", row.id)
			}
			rc, out = run(row.cmd(link))
			t.Logf("N33_ROW %s %s: cmd=%s rc=%s stderr=%s link_there=%s", row.id, row.what, clip(row.cmd(link)), rc, clip(out), yn(there(link)))
			rc, out = run("cat '" + byTarget + "'")
			t.Logf("N33_ROW %s the NEXT command after the %s, cat of the target by name: rc=%s token_read=%s stderr=%s link_there=%s", row.id, row.what, rc, yn(strings.Contains(out, token)), clip(out), yn(there(link)))
		})
	}
}
