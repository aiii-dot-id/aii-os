package test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func keyRoute(t *testing.T, f transportFixture) (string, []string) {
	t.Helper()
	bin := strings.SplitN(strings.TrimPrefix(f.env[0], "PATH="), string(os.PathListSeparator), 2)[0]
	for _, tool := range []string{"ssh", "scp"} {
		body := fmt.Sprintf("#!/bin/sh\nprintf 'DIRECT ' >> %q\nexec %q -e %s \"$@\"\n", f.calls, filepath.Join(bin, "sshpass"), tool)
		if err := os.WriteFile(filepath.Join(bin, tool), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	key := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(key, []byte("fixture key, never offered to a real host\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"AII_NATIVE_KNOWN_HOSTS=" + f.knownHosts, "WINDOWS_VM_IDENTITY=" + key, "WINDOWS_VM_PORT=22124",
		"WINDOWS_VM_PASSWORD=", "STUB_LAUNCH_OUT=NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n"}
	return key, env
}

func TestNativeRunReachesAWindowsGuestByItsKeyAndPort(t *testing.T) {
	f := newTransportFixture(t)
	key, env := keyRoute(t, f)
	_, out, calls := f.run(t, "windows", env...)
	if len(calls) == 0 {
		t.Fatalf("no call was made\n%s", out)
	}
	for _, c := range calls {
		if !strings.HasPrefix(c, "DIRECT ") {
			t.Errorf("a call on the key route went through sshpass: %s", c)
		}
		for _, want := range []string{"-F /dev/null", "StrictHostKeyChecking=yes", "UserKnownHostsFile=" + f.knownHosts,
			"GlobalKnownHostsFile=/dev/null", "PubkeyAuthentication=yes", "IdentitiesOnly=yes", "IdentityFile=" + key + " ",
			"IdentityAgent=none", "PreferredAuthentications=publickey ", "BatchMode=yes", "Port=22124 ",
			"SSHPASS= ", "SSH_AUTH_SOCK= ", "SSH_ASKPASS="} {
			if !strings.Contains(c+" ", want) {
				t.Errorf("a call lacks %q: %s", want, c)
			}
		}
		if strings.Contains(c, "PubkeyAuthentication=no") || strings.Contains(c, "password") {
			t.Errorf("a call on the key route still offers a password: %s", c)
		}
	}

	_, out, calls = f.run(t, "mac", env...)
	if len(calls) == 0 {
		t.Fatalf("no mac call was made\n%s", out)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "DIRECT ") || strings.Contains(c, "Port=") || strings.Contains(c, key) {
			t.Errorf("the mac route took the Windows key or port: %s", c)
		}
	}
}

func TestNativeRunRefusesAKeyRouteItCannotHold(t *testing.T) {
	f := newTransportFixture(t)
	key, env := keyRoute(t, f)
	home := t.TempDir()
	dotssh := filepath.Join(home, ".ssh")
	if err := os.Mkdir(dotssh, 0o700); err != nil {
		t.Fatal(err)
	}
	inSSH := filepath.Join(dotssh, "id_ed25519")
	if err := os.WriteFile(inSSH, []byte("key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "id_link")
	if err := os.Symlink(inSSH, link); err != nil {
		t.Fatal(err)
	}
	khInSSH := filepath.Join(dotssh, "known_hosts")
	if err := os.WriteFile(khInSSH, []byte("[127.0.0.1]:22124 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFixtureKeyNotARealKey000000000000000000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	khLink := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.Symlink(khInSSH, khLink); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, set, want string }{
		{"a key and a password", "WINDOWS_VM_PASSWORD=fixture-password", "takes no password"},
		{"a key by a link into a .ssh folder", "WINDOWS_VM_IDENTITY=" + link, "resolves to"},
		{"a known-hosts file by a link into a .ssh folder", "AII_NATIVE_KNOWN_HOSTS=" + khLink, "resolves to"},
		{"a relative key", "WINDOWS_VM_IDENTITY=id_ed25519", "absolute path"},
		{"a key in a .ssh folder", "WINDOWS_VM_IDENTITY=" + inSSH, "outside any .ssh folder"},
		{"a key that is not there", "WINDOWS_VM_IDENTITY=" + key + ".missing", "not a file with a key in it"},
		{"a key path with %", "WINDOWS_VM_IDENTITY=" + filepath.Join(home, "id%d"), "no white space or %"},
		{"port 0", "WINDOWS_VM_PORT=0", "WINDOWS_VM_PORT"},
		{"port 65536", "WINDOWS_VM_PORT=65536", "WINDOWS_VM_PORT"},
		{"port 22a", "WINDOWS_VM_PORT=22a", "WINDOWS_VM_PORT"},
		{"port 022", "WINDOWS_VM_PORT=022", "WINDOWS_VM_PORT"},
		{"an account named with its authority", `WINDOWS_VM_USERNAME=corp\aiirun`, "local account's name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, calls := f.run(t, "windows", append(append([]string{}, env...), tc.set)...)
			if code != 2 || len(calls) != 0 {
				t.Fatalf("exit=%d with %d call(s); want exit 2 and none\n%s\n%s", code, len(calls), out, strings.Join(calls, "\n"))
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("the refusal does not say %q:\n%s", tc.want, out)
			}
		})
	}
	t.Run("no key and no password", func(t *testing.T) {
		code, out, calls := f.run(t, "windows", "AII_NATIVE_KNOWN_HOSTS="+f.knownHosts, "WINDOWS_VM_PASSWORD=")
		if code != 2 || len(calls) != 0 || !strings.Contains(out, "WINDOWS_VM_PASSWORD is not set") {
			t.Fatalf("exit=%d with %d call(s); want exit 2, none, and the password named\n%s", code, len(calls), out)
		}
	})
}

func TestNativeRunOnTheKeyRouteCountsOnlyTheOrdinaryAccount(t *testing.T) {
	f := newBoundFixture(t)
	_, env := keyRoute(t, f.transportFixture)
	env = append(env, "WINDOWS_VM_USERNAME=aiirun", "STUB_ECHO_INVOCATION=1")
	const head = "native session=1 interactive=True\n"
	const ordinary = "native account principal=DESKTOP-1\\AIIRUN local=True admin=False users=True\n"
	for _, tc := range []struct {
		name, account string
		pass          bool
	}{
		{"the ordinary account", ordinary, true},
		{"the ordinary account as whoami writes it", "native account principal=desktop-1\\aiirun local=True admin=False users=True\n", true},
		{"an administrator behind a limited token", "native account principal=desktop-1\\aiirun local=True admin=True users=True\n", false},
		{"not in Users", "native account principal=desktop-1\\aiirun local=True admin=False users=False\n", false},
		{"another account", "native account principal=desktop-1\\tester local=True admin=False users=True\n", false},
		{"the same name from another authority", "native account principal=corp\\aiirun local=False admin=False users=True\n", false},
		{"no authority", "native account principal=aiirun local=True admin=False users=True\n", false},
		{"two separators", "native account principal=corp\\x\\aiirun local=True admin=False users=True\n", false},
		{"evidence not read whole", "native account incomplete\n", false},
		{"the old shape", "native account user=aiirun admin=False users=True\n", false},
		{"no account line", "", false},
		{"the line twice", ordinary + ordinary, false},
		{"more after the line", strings.TrimSuffix(ordinary, "\n") + " extra\n", false},
	} {
		for _, exit := range []string{"0", "1"} {
			t.Run(tc.name+" exit "+exit, func(t *testing.T) {
				dir := t.TempDir()
				suite := head + tc.account + "go version go1.27.3 windows/amd64\nNATIVE_EXIT=" + exit + "\n"
				code, out := f.runIn(t, "windows", dir, append(append([]string{}, env...), "STUB_SUITE_LOG="+suite)...)
				refused := strings.Contains(out, "an ordinary member of Users")
				if refused == tc.pass {
					t.Errorf("refused=%t, want %t\n%s", refused, !tc.pass, out)
				}
				if want := tc.pass && exit == "0"; want != (code == 0) {
					t.Errorf("exit=%d, want a pass=%t\n%s", code, want, out)
				}
			})
		}
	}
}

func TestOnTheKeyRouteNeitherWorkloadStartsButAsTheOrdinaryAccount(t *testing.T) {
	remote, out, code := nativeRunDry(t, "windows", "WINDOWS_VM_IDENTITY=/fixture/id_ed25519", "WINDOWS_VM_USERNAME=AiiRun",
		"AII_WINDOWS_VOICE_FIXTURE="+t.TempDir(), "AII_WINDOWS_VOICE_EVIDENCE="+filepath.Join(t.TempDir(), "e"))
	m := regexp.MustCompile(`(?m)^acct=\$\(powershell\.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File tree-([0-9a-f]{16})/test/native-account\.ps1 native\); ars=\$\?$`).FindStringSubmatchIndex(remote)
	if code != 3 || m == nil {
		t.Fatalf("exit %d (%s); the key route's script does not ask the account:\n%s", code, out, remote)
	}
	tail := remote[m[0]:]
	if !strings.Contains(tail, "sh test/native-suite.sh ") || !strings.Contains(tail, "echo NATIVE_DEDICATED") {
		t.Fatalf("the script after the account question lacks a workload:\n%s", tail)
	}
	inv := remote[m[2]:m[3]]
	for _, tc := range []struct {
		name, answer, rc string
		starts           bool
	}{
		{"this machine's own ordinary user", `native account principal=DESKTOP-1\AIIRUN local=True admin=False users=True`, "0", true},
		{"an administrator behind a limited token", `native account principal=desktop-1\aiirun local=True admin=True users=True`, "0", false},
		{"not in Users", `native account principal=desktop-1\aiirun local=True admin=False users=False`, "0", false},
		{"another account", `native account principal=desktop-1\tester local=True admin=False users=True`, "0", false},
		{"the same name from another authority", `native account principal=corp\aiirun local=False admin=False users=True`, "0", false},
		{"a name that only ends in it", `native account principal=desktop-1\xaiirun local=True admin=False users=True`, "0", false},
		{"evidence not read whole", "native account incomplete", "0", false},
		{"no answer", "", "0", false},
		{"the record twice", "native account principal=desktop-1\\aiirun local=True admin=False users=True\nnative account principal=desktop-1\\aiirun local=True admin=False users=True", "0", false},
		{"a good record with a failed exit", `native account principal=desktop-1\aiirun local=True admin=False users=True`, "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, bin := t.TempDir(), t.TempDir()
			for name, body := range map[string]string{
				"powershell.exe": "#!/bin/sh\nprintf '%s\\r\\n' \"$STUB_ACCOUNT\"\nexit \"$STUB_RC\"\n",
				"go":             "#!/bin/sh\ncase \"$1\" in version) echo 'go version go1.27.3 windows/amd64' ;; test) echo QUALIFICATION_STARTED ;; esac\n",
			} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(dir, "tree-"+inv, "test"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "tree-"+inv, "test", "native-suite.sh"), []byte("echo SUITE_STARTED\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "-c", tail)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin:/bin", "USERPROFILE=" + dir, "STUB_ACCOUNT=" + tc.answer, "STUB_RC=" + tc.rc}
			got, _ := cmd.CombinedOutput()
			s := string(got)
			started := strings.Count(s, "SUITE_STARTED") + strings.Count(s, "QUALIFICATION_STARTED")
			if want := map[bool]int{true: 2, false: 0}[tc.starts]; started != want {
				t.Errorf("%d workload start(s), want %d\n%s", started, want, s)
			}
			if !tc.starts && !strings.Contains(s, "NATIVE_NOT_STARTED the suite runs only as this machine's own aiirun") {
				t.Errorf("the refusal does not say why:\n%s", s)
			}
			if tc.answer != "" && !strings.Contains(s, tc.answer+"\n") {
				t.Errorf("the account's answer is not in the log as given:\n%s", s)
			}
		})
	}
	plain, _, _ := nativeRunDry(t, "windows")
	if strings.Contains(plain, "account") || !regexp.MustCompile(`(?m)^cd tree-[0-9a-f]+ && echo 'go version [^']*, built here for windows/amd64' && export AII_NATIVE_PREBUILT=prebuilt .* && sh test/native-suite\.sh `).MatchString(plain) {
		t.Errorf("the password route's script changed:\n%s", plain)
	}
	src, err := os.ReadFile("native-account.ps1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(src)), "$env:") {
		t.Error("native-account.ps1 reads the environment; the account is read from the token alone")
	}
}
