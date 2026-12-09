//go:build (darwin && !ios) || (linux && !android)

package tools

import (
	"errors"
	"os/user"
	"testing"
)

func TestStep17TheStoreLineOpensAsTheIdentitysAndSaysTheNextStep(t *testing.T) {
	noEntry := "This account (uid 4242) has no entry in /etc/passwd. The packaged Linux build looks up accounts in /etc/passwd only, so an account known only to a directory service such as LDAP or SSSD cannot run the shell. Run the identity as an account listed in /etc/passwd."
	for _, c := range []struct {
		name string
		r    *storeRefusal
		goos string
		want string
	}{
		{"C1", &storeRefusal{cause: storeHoldsIdentity, data: "/h/.ssh"}, "darwin", "Move the identity's folder out of /h/.ssh, or unset the variable that names /h/.ssh."},
		{"C6", &storeRefusal{cause: storeOverrideNotAbsolute, data: "NETRC"}, "linux", "Set NETRC to an absolute path, or unset it."},
		{"C7", &storeRefusal{cause: storeNotAbsolute, data: "relative/.ssh"}, "linux", "A credential location may not be the root folder or a relative path: check the account's home and the variables that name credential locations, then start the identity again."},
		{"C8", &storeRefusal{cause: storeNotIdentified, data: "/h/.loop"}, "darwin", "Fix what keeps this account from following /h/.loop to the folder it names (a link loop, or a folder it cannot read), then start the identity again."},
		{"C3, no entry, Linux", &storeRefusal{cause: storeNoAccount, data: "4242", err: user.UnknownUserIdError(4242)}, "linux", noEntry},
		{"C3, no entry, macOS", &storeRefusal{cause: storeNoAccount, data: "4242", err: user.UnknownUserIdError(4242)}, "darwin", ""},
		{"C3, another lookup failure", &storeRefusal{cause: storeNoAccount, data: "4242", err: errors.New("the account file could not be read")}, "linux", ""},
		{"C4", &storeRefusal{cause: storeOtherAccount, data: "4242"}, "linux", "Check this account's entry in /etc/passwd, then start the identity again."},
		{"C5, Linux", &storeRefusal{cause: storeNoHome, data: "relative"}, "linux", "Give the account an absolute home folder in /etc/passwd, then start the identity again."},
		{"C5, macOS", &storeRefusal{cause: storeNoHome, data: "relative"}, "darwin", ""},
		{"unclassified", &storeRefusal{cause: storeUnclassified, err: errors.New("for the test")}, "linux", ""},
	} {
		if got := c.r.nextStep(c.goos); got != c.want {
			t.Errorf("%s on %s: the next step is\n %q\nwant\n %q", c.name, c.goos, got, c.want)
		}
	}
	r := &storeRefusal{cause: storeOverrideNotAbsolute, data: "NETRC"}
	want := "the shell did not run: the account's credential stores could not be identified, and the shell runs only with them hidden: NETRC does not name an absolute credential location. Set NETRC to an absolute path, or unset it."
	if got := r.told(); got != want {
		t.Errorf("the operator's line is\n %q\nwant\n %q", got, want)
	}
}
