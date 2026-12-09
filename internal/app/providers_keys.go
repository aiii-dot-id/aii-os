package app

import (
	"fmt"
)

type keyAddressError struct{ msg string }

func (e *keyAddressError) Error() string { return e.msg }

func movedKeyRefusal(cfg *Config, stored, next providerEntry, keepsStoredKey bool) error {
	if sameOrigin(stored.URL, next.URL) {
		return nil
	}
	shown := func(raw string) string {
		if o := addressOrigin(raw); o != "" {
			return o
		}
		return raw
	}
	refuse := func(what, remedy string) error {
		return &keyAddressError{fmt.Sprintf("provider %q: the address changed from %s to %s, and %s. %s Nothing was saved.",
			next.Name, shown(stored.URL), shown(next.URL), what, remedy)}
	}
	switch {
	case keepsStoredKey:
		return refuse("the stored key was entered for the first",
			"Enter the key again for the new address, or clear the stored key.")
	case next.APIKeyEnv != "" && next.APIKeyEnv == stored.APIKeyEnv:
		return refuse(fmt.Sprintf("this entry's key is read from the variable %s, which providers.json names for it (api_key_env) at the first", next.APIKeyEnv),
			"Change the address in providers.json, beside the variable.")
	case next.VendorKeyEnv != "":

		return refuse(fmt.Sprintf("this entry's key is read from the variable %s, which providers.json names for it (vendor_key_env) at the first", next.VendorKeyEnv),
			"Change the address in providers.json, beside the variable.")
	case next.Credential != "" && !atCredentialsAddress(next):
		return refuse(fmt.Sprintf("this entry uses the %s credential, which the card does not send to another address", next.Credential),
			"Change the address in providers.json, or save the new address with no credential.")
	}
	for _, b := range blockKeyEnvs(cfg, next) {
		if vendorKeyEnvOwner(b.env) == "" {
			return refuse(fmt.Sprintf("this entry's key is read from the variable %s, which config.json names for it (%s)", b.env, b.key),
				"Change the address in providers.json.")
		}
	}
	return nil
}

func atCredentialsAddress(e providerEntry) bool {
	for _, shipped := range embeddedRegistry().Providers {
		if shipped.Credential == e.Credential && sameOrigin(shipped.URL, e.URL) {
			return true
		}
	}
	return false
}

func credentialAddressRefusal(e providerEntry) error {
	if e.Credential == "" || e.CredentialOptions["base_url"] != "" || atCredentialsAddress(e) {
		return nil
	}
	home := credentialsHome(e.Credential)
	if home == "" {
		return nil
	}
	at := addressOrigin(e.URL)
	if at == "" {
		at = "an address that is not a URL"
	}
	return &keyAddressError{fmt.Sprintf("provider %q: the %s credential was not sent: it goes only to %s, the address this release ships for it, and this entry is at %s. "+
		"To send it to another address, name that address on this entry in providers.json (credential_options.base_url)",
		e.Name, e.Credential, home, at)}
}

func cardKeyRefusal(cfg *Config, stored *providerEntry, next providerEntry, keepsStoredKey bool) error {
	named := ""
	if stored != nil {
		named = stored.APIKeyEnv
	}
	if next.APIKeyEnv != "" && next.APIKeyEnv != named {
		return &keyAddressError{fmt.Sprintf("provider %q: this save names the variable %s for the entry's key (api_key_env), and providers.json does not name it for this entry. "+
			"A save from the dashboard keeps the variable the file names, or clears it: a new one is named in providers.json, beside the entry's address. Nothing was saved.",
			next.Name, next.APIKeyEnv)}
	}
	if next.Credential != "" && (stored == nil || next.Credential != stored.Credential) && !atCredentialsAddress(next) {
		at := addressOrigin(next.URL)
		if home := credentialsHome(next.Credential); home != "" {
			return &keyAddressError{fmt.Sprintf("provider %q: this save attaches the %s credential, and the entry is at %s. "+
				"The dashboard attaches that credential only to an entry at %s, the address it is for; for another address, name the credential on the entry in providers.json. Nothing was saved.",
				next.Name, next.Credential, at, home)}
		}
		return &keyAddressError{fmt.Sprintf("provider %q: this save attaches the %s credential, and the entry is at %s. "+
			"The dashboard attaches a credential only at the address this release ships for it, and it ships none for this one: name the credential on the entry in providers.json. Nothing was saved.",
			next.Name, next.Credential, at)}
	}
	if stored == nil {
		return nil
	}
	return movedKeyRefusal(cfg, *stored, next, keepsStoredKey)
}

func credentialsHome(credential string) string {
	for _, shipped := range embeddedRegistry().Providers {
		if shipped.Credential == credential {
			return addressOrigin(shipped.URL)
		}
	}
	return ""
}

type blockKeyEnv struct{ key, env string }

func blockKeyEnvs(cfg *Config, e providerEntry) []blockKeyEnv {
	if cfg == nil {
		return nil
	}
	var out []blockKeyEnv
	if env := keyEnvFor(cfg.LLM.Provider, cfg.LLM.APIKeyEnv, e); env != "" {
		out = append(out, blockKeyEnv{"llm.api_key_env", env})
	}
	if stt := cfg.Speech.STT; stt.Provider == e.Name && stt.APIKeyEnv != "" {
		out = append(out, blockKeyEnv{"speech.stt.api_key_env", stt.APIKeyEnv})
	}
	if tts := cfg.Speech.TTS; tts.Provider == e.Name && tts.APIKeyEnv != "" {
		out = append(out, blockKeyEnv{"speech.tts.api_key_env", tts.APIKeyEnv})
	}
	return out
}
