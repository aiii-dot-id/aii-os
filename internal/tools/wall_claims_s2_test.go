package tools

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/hostcap"
)

func TestFormatShellWallFloorSentenceMatrix(t *testing.T) {
	cases := []struct {
		name           string
		clause         string
		nativeClause   string
		nativeSentence string
		hasShell       bool
		hasNative      bool
		want           string
	}{
		{
			name:           "darwin_shell_and_native",
			clause:         "Your shell runs behind Seatbelt, which restricts file access and has no network rule",
			nativeClause:   unixNativePluginBrokerClause,
			nativeSentence: unixNativePluginBrokerSentence,
			hasShell:       true,
			hasNative:      true,
			want:           "Your shell runs behind Seatbelt, which restricts file access and has no network rule; native plugins reach the network only through the host's broker under a grant.",
		},
		{
			name:           "linux_non_root_shell_and_native",
			clause:         "Your shell runs behind bubblewrap, which restricts file access and has no network rule",
			nativeClause:   unixNativePluginBrokerClause,
			nativeSentence: unixNativePluginBrokerSentence,
			hasShell:       true,
			hasNative:      true,
			want:           "Your shell runs behind bubblewrap, which restricts file access and has no network rule; native plugins reach the network only through the host's broker under a grant.",
		},
		{
			name:           "linux_root_shell_and_native",
			clause:         "Because this identity runs as root on Linux, your shell has no operating-system wall (only the best-effort command-text check) and no network rule",
			nativeClause:   unixNativePluginBrokerClause,
			nativeSentence: unixNativePluginBrokerSentence,
			hasShell:       true,
			hasNative:      true,
			want:           "Because this identity runs as root on Linux, your shell has no operating-system wall (only the best-effort command-text check) and no network rule; native plugins reach the network only through the host's broker under a grant.",
		},
		{
			name:           "windows_shell_and_native",
			clause:         "Your shell runs at Windows Low integrity, which restricts writes and blocks reads of places the host labels secret, and the shell's wall has no network rule",
			nativeClause:   winNativePluginBrokerClause,
			nativeSentence: winNativePluginBrokerSentence,
			hasShell:       true,
			hasNative:      true,
			want:           "Your shell runs at Windows Low integrity, which restricts writes and blocks reads of places the host labels secret, and the shell's wall has no network rule; on Windows, the launcher requests no internet or private-network access for native plugins and broker access requires a grant.",
		},
		{
			name:           "windows_shell_disabled_native_only",
			clause:         "Your shell runs at Windows Low integrity, which restricts writes and blocks reads of places the host labels secret, and the shell's wall has no network rule",
			nativeClause:   winNativePluginBrokerClause,
			nativeSentence: winNativePluginBrokerSentence,
			hasShell:       false,
			hasNative:      true,
			want:           "On Windows, the launcher requests no internet or private-network access for native plugins and broker access requires a grant.",
		},
		{
			name:           "fallback_shell_and_native",
			clause:         "Your shell has no operating-system wall on this system and the shell's wall has no network rule",
			nativeClause:   unixNativePluginBrokerClause,
			nativeSentence: unixNativePluginBrokerSentence,
			hasShell:       true,
			hasNative:      true,
			want:           "Your shell has no operating-system wall on this system and the shell's wall has no network rule; native plugins reach the network only through the host's broker under a grant.",
		},
		{
			name:           "shell_only_no_native",
			clause:         "Your shell has no operating-system wall on this system and the shell's wall has no network rule",
			nativeClause:   unixNativePluginBrokerClause,
			nativeSentence: unixNativePluginBrokerSentence,
			hasShell:       true,
			hasNative:      false,
			want:           "Your shell has no operating-system wall on this system and the shell's wall has no network rule.",
		},
		{
			name:           "native_only_shell_disabled",
			clause:         "Your shell runs behind bubblewrap, which restricts file access and has no network rule",
			nativeClause:   unixNativePluginBrokerClause,
			nativeSentence: unixNativePluginBrokerSentence,
			hasShell:       false,
			hasNative:      true,
			want:           "Native plugins reach the network only through the host's broker under a grant.",
		},
		{
			name:           "mobile_neither_shell_nor_native",
			clause:         "Your shell has no operating-system wall on this system and the shell's wall has no network rule",
			nativeClause:   unixNativePluginBrokerClause,
			nativeSentence: unixNativePluginBrokerSentence,
			hasShell:       false,
			hasNative:      false,
			want:           "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatShellWallFloorSentence(tc.clause, tc.nativeClause, tc.nativeSentence, tc.hasShell, tc.hasNative)
			if got != tc.want {
				t.Fatalf("got:\n  %q\nwant:\n  %q", got, tc.want)
			}
		})
	}
}

func TestFormatShellWallTurnFactHeadings(t *testing.T) {
	shell := "Your shell runs behind bubblewrap, which restricts file access and has no network rule"
	for _, tc := range []struct {
		name                string
		hasShell, hasNative bool
		want                string
	}{
		{"shell and native", true, true, "### Your shell and native plugins (this request)\n" + shell + "; " + unixNativePluginBrokerClause + "."},
		{"native only", false, true, "### Your native plugins (this request)\n" + unixNativePluginBrokerSentence},
		{"shell only", true, false, "### Your shell (this request)\n" + shell + "."},
		{"neither", false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := formatShellWallTurnFact(shell, unixNativePluginBrokerClause, unixNativePluginBrokerSentence, tc.hasShell, tc.hasNative)
			if got != tc.want {
				t.Fatalf("got:\n  %q\nwant:\n  %q", got, tc.want)
			}
		})
	}
}

func TestRegistryShellWallTurnFact(t *testing.T) {
	reg := NewRegistry(t.TempDir(), firewall.DefaultPolicy(), Timeouts{})
	hasNative := hostcap.Can(hostcap.NativeChild).Available
	for _, offered := range []bool{true, false} {
		got := reg.ShellWallTurnFact(offered)
		want := formatShellWallTurnFact(shellWallFloorClause(), nativePluginFloorClause(), nativePluginFloorSentence(), offered, hasNative)
		if got != want {
			t.Fatalf("shell offered=%v:\n  got:  %q\n  want: %q", offered, got, want)
		}
		if offered && !strings.Contains(got, "no network rule") {
			t.Fatalf("a request that offers the shell is not told the shell has no network rule: %q", got)
		}
		if !offered && strings.Contains(got, shellWallFloorClause()) {
			t.Fatalf("a request that offers no shell is told of its wall: %q", got)
		}
	}
	reg.SetSandboxOff(true)
	for _, offered := range []bool{true, false} {
		if got := reg.ShellWallTurnFact(offered); got != "" {
			t.Fatalf("sandbox off, shell offered=%v: want no fact, got %q", offered, got)
		}
	}
}
