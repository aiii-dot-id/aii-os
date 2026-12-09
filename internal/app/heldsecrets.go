package app

import (
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

func (a *App) heldSecrets() secretscreen.HeldSet {
	return a.withActiveAccessCode(secretscreen.Held(a.heldValues()...))
}

func (a *App) heldSecretsForBirth(founding string) secretscreen.HeldSet {
	return a.withActiveAccessCode(secretscreen.Held(append(a.heldValues(), founding)...))
}

func (a *App) withActiveAccessCode(set secretscreen.HeldSet) secretscreen.HeldSet {
	if a.dashboard != nil {
		if hash, normRunes, ok := a.dashboard.ActiveAccessCodeDigest(); ok {
			set = set.WithAccessCodeDigest(hash, normRunes)
		}
	}
	return set
}

func (a *App) heldValues() []string {
	var values []string
	entry, _ := a.activeRuntime()
	values = append(values, entryKeys(entry)...)
	for _, later := range a.failoverListed() {
		values = append(values, entryKeys(later)...)
	}
	if token := a.dashboardToken(); token != "" {
		sum := sha256.Sum256([]byte(token))
		values = append(values, token, hex.EncodeToString(sum[:]))
	}
	return values
}

func entryKeys(entry providerEntry) []string {
	values := []string{entry.APIKey}
	if entry.APIKeyEnv != "" {
		values = append(values, os.Getenv(entry.APIKeyEnv))
	}
	if env, _, _ := lentKeyEnv(entry); env != "" {
		values = append(values, os.Getenv(env))
	}
	return values
}
