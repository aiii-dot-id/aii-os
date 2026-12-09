package tools

import "github.com/aiii-dot-id/aii-os/internal/hostcap"

const (
	unixNativePluginBrokerClause   = "native plugins reach the network only through the host's broker under a grant"
	unixNativePluginBrokerSentence = "Native plugins reach the network only through the host's broker under a grant."
	winNativePluginBrokerClause    = "on Windows, the launcher requests no internet or private-network access for native plugins and broker access requires a grant"
	winNativePluginBrokerSentence  = "On Windows, the launcher requests no internet or private-network access for native plugins and broker access requires a grant."
)

func formatShellWallFloorSentence(shellClause, nativeClause, nativeSentence string, hasShell, hasNative bool) string {
	if hasShell && shellClause != "" {
		if hasNative && nativeClause != "" {
			return shellClause + "; " + nativeClause + "."
		}
		return shellClause + "."
	}
	if hasNative && nativeSentence != "" {
		return nativeSentence
	}
	return ""
}

func formatShellWallTurnFact(shellClause, nativeClause, nativeSentence string, hasShell, hasNative bool) string {
	sentence := formatShellWallFloorSentence(shellClause, nativeClause, nativeSentence, hasShell, hasNative)
	if sentence == "" {
		return ""
	}
	shell := hasShell && shellClause != ""
	native := hasNative && ((shell && nativeClause != "") || (!shell && nativeSentence != ""))
	heading := "### Your native plugins (this request)"
	switch {
	case shell && native:
		heading = "### Your shell and native plugins (this request)"
	case shell:
		heading = "### Your shell (this request)"
	}
	return heading + "\n" + sentence
}

func (r *Registry) ShellWallTurnFact(shellOffered bool) string {
	if r == nil || r.SandboxOff() {
		return ""
	}
	fact := formatShellWallTurnFact(
		shellWallFloorClause(),
		nativePluginFloorClause(),
		nativePluginFloorSentence(),
		shellOffered,
		hostcap.Can(hostcap.NativeChild).Available,
	)

	if hidden := r.shellHidesConfigurationFolder(); shellOffered && shellWallFloorClause() != "" && fact != "" && hidden != "" {
		fact += " " + hidden
	}
	return fact
}

const ShellConfigurationFolderPlace = "sub.config-directory"
