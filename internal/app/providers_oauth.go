package app

import (
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"strings"
)

func cloneOAuth(in map[string]oauth.Provider) map[string]oauth.Provider {
	if in == nil {
		return nil
	}
	out := make(map[string]oauth.Provider, len(in))
	for name := range in {
		out[name], _ = oauth.ProviderTemplate(name, in)
	}
	return out
}

func (r *providerRegistry) oauthContracts() map[string]oauth.Provider {
	out := cloneOAuth(embeddedRegistry().OAuth)
	if out == nil {
		out = map[string]oauth.Provider{}
	}
	if r != nil {
		lend := func(own *oauth.Provider, from map[string]string) {
			for k, v := range from {
				named := false
				for have := range own.TokenHeaders {
					named = named || strings.EqualFold(have, k)
				}
				if !named {
					if own.TokenHeaders == nil {
						own.TokenHeaders = map[string]string{}
					}
					own.TokenHeaders[k] = v
				}
			}
		}

		var added []string
		for name := range r.OAuth {
			own, _ := oauth.ProviderTemplate(name, r.OAuth)
			if shipped, ok := embeddedRegistry().OAuth[name]; ok {
				lend(&own, shipped.TokenHeaders)
			} else {
				added = append(added, name)
			}
			out[name] = own
		}

		for _, name := range added {
			own := out[name]
			lend(&own, out[broker.CustomContract].TokenHeaders)
			out[name] = own
		}
	}
	return out
}

func bindOAuth(reg *providerRegistry) error {
	catalog := reg.oauthContracts()
	defaults := map[string]string{}
	for _, e := range embeddedRegistry().Providers {
		if e.OAuth != "" {
			defaults[e.Credential] = e.OAuth
		}
	}
	for i := range reg.Providers {
		e := &reg.Providers[i]
		if e.OAuth == "" && defaults[e.Credential] != "" {
			e.OAuth = defaults[e.Credential]
			reg.lentTo(e.Name).oauth = e.OAuth
		}
		e.signIn = oauth.Provider{}
		if e.OAuth != "" {
			p, ok := oauth.ProviderTemplate(e.OAuth, catalog)
			if !ok {
				return fmt.Errorf("provider %q names unknown OAuth contract %q", e.Name, e.OAuth)
			}
			e.signIn = p
		}

		params, err := oauth.ParamsFromOptions(e.signIn.Params(), e.CredentialOptions)
		if err != nil {
			return fmt.Errorf("provider %q: %w", e.Name, err)
		}
		e.signIn.ClientID = params.ClientID
		e.signIn.AuthorizeURL = params.AuthorizeURL
		e.signIn.TokenURL = params.TokenURL
		e.signIn.RedirectURI = params.RedirectURI
		e.signIn.BaseScopes = strings.Fields(params.Scope)
		e.signIn.AuthorizeParams = params.AuthorizeParams
		e.signIn.TokenParams = params.TokenParams
		e.signIn.ResourceHeaders = params.ResourceHeaders
		e.signIn.ClaimHeaders = params.ClaimHeaders
	}
	return nil
}

func (a *App) oauthContracts() (map[string]oauth.Provider, error) {
	reg, err := a.loadProviders()
	oauthContractsStep("read")
	if err != nil {
		return nil, err
	}
	return reg.oauthContracts(), nil
}
