package pluginhost

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

const WebhooksFile = "webhooks.json"

const (
	MaxWebhooks                  = 16
	DefaultWebhookBytes          = 64 << 10
	MaxWebhookBytes              = 256 << 10
	DefaultWebhookMaxSkewSeconds = 300
	MaxWebhookMaxSkewSeconds     = 3600
)

const (
	SchemeHMACSHA256Hex = "hmac-sha256-hex"

	SchemeHMACSHA256Base64 = "hmac-sha256-base64"

	SchemeHMACSHA256Timestamped = "hmac-sha256-timestamped"

	SchemeTwilio = "twilio"

	SchemeToken = "token"

	SchemeGoogleOIDC = "google-oidc"
)

var (
	reWebhookPath = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}(/[a-z0-9][a-z0-9_-]{0,63}){0,3}$`)
	reHeaderName  = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

type WebhookSignature struct {
	Scheme string `json:"scheme"`
	Header string `json:"header"`
	Prefix string `json:"prefix,omitempty"`

	SecretSetting string `json:"secret_setting,omitempty"`

	EmailSetting string `json:"email_setting,omitempty"`

	TimestampHeader  string `json:"timestamp_header,omitempty"`
	DeliveryIDHeader string `json:"delivery_id_header,omitempty"`
	MaxSkewSeconds   int    `json:"max_skew_seconds,omitempty"`
}

func (s *WebhookSignature) EffectiveMaxSkewSeconds() int {
	if s == nil || s.MaxSkewSeconds <= 0 {
		return DefaultWebhookMaxSkewSeconds
	}
	return s.MaxSkewSeconds
}

type WebhookDecl struct {
	Path         string            `json:"path"`
	Operation    string            `json:"operation"`
	Signature    *WebhookSignature `json:"signature"`
	MaxBodyBytes int               `json:"max_body_bytes,omitempty"`
}

type WebhooksError struct {
	PluginID string
	Detail   string
}

func (e *WebhooksError) Error() string {
	return fmt.Sprintf("pluginhost: %s: %s is not a webhook declaration the host honors: %s", e.PluginID, WebhooksFile, e.Detail)
}

func (e *WebhooksError) WaitsOnPackage() bool { return true }

func ParseWebhooks(raw []byte, methods []string, settings []SettingDecl) ([]WebhookDecl, error) {
	var decls []WebhookDecl
	if err := readDeclaration(raw, &decls, "a list of webhooks", "trailing content after the list"); err != nil {
		return nil, err
	}
	if len(decls) > MaxWebhooks {
		return nil, fmt.Errorf("%d webhooks; at most %d", len(decls), MaxWebhooks)
	}
	known := map[string]bool{}
	for _, m := range methods {
		known[m] = true
	}
	secrets, strs := map[string]bool{}, map[string]bool{}
	for _, s := range settings {
		switch s.Type {
		case SettingSecret:
			secrets[s.Key] = true
		case SettingString:
			strs[s.Key] = true
		}
	}
	paths := map[string]bool{}
	for i, d := range decls {
		if !reWebhookPath.MatchString(d.Path) {
			return nil, fmt.Errorf("webhook %d: path %q is not lowercase segments (at most four, 64 bytes each)", i, d.Path)
		}
		if paths[d.Path] {
			return nil, fmt.Errorf("webhook path %q declared twice", d.Path)
		}
		paths[d.Path] = true
		if !known[d.Operation] {
			return nil, fmt.Errorf("webhook %q: operation %q is not a method this package declares", d.Path, d.Operation)
		}
		if d.Signature == nil {
			return nil, fmt.Errorf("webhook %q: a signature is required; the public origin is public", d.Path)
		}
		switch d.Signature.Scheme {
		case SchemeHMACSHA256Hex, SchemeHMACSHA256Base64, SchemeHMACSHA256Timestamped, SchemeTwilio, SchemeToken, SchemeGoogleOIDC:
		default:
			return nil, fmt.Errorf("webhook %q: scheme %q is not hmac-sha256-hex, hmac-sha256-base64, hmac-sha256-timestamped, twilio, token or google-oidc", d.Path, d.Signature.Scheme)
		}
		if !reHeaderName.MatchString(d.Signature.Header) {
			return nil, fmt.Errorf("webhook %q: header %q is not a header name", d.Path, d.Signature.Header)
		}
		if len(d.Signature.Prefix) > 32 {
			return nil, fmt.Errorf("webhook %q: prefix over 32 bytes", d.Path)
		}
		if d.Signature.Scheme == SchemeGoogleOIDC {
			if !strings.EqualFold(d.Signature.Header, "Authorization") || d.Signature.Prefix != "Bearer " {
				return nil, fmt.Errorf("webhook %q: google-oidc travels as \"Authorization: Bearer \"; header and prefix must say so", d.Path)
			}
			if d.Signature.SecretSetting != "" {
				return nil, fmt.Errorf("webhook %q: google-oidc verifies no shared secret; secret_setting must be absent", d.Path)
			}
			if !strs[d.Signature.EmailSetting] {
				return nil, fmt.Errorf("webhook %q: email_setting %q is not a string-typed setting this package declares", d.Path, d.Signature.EmailSetting)
			}
		} else {
			if d.Signature.EmailSetting != "" {
				return nil, fmt.Errorf("webhook %q: email_setting belongs to google-oidc only", d.Path)
			}
			if !secrets[d.Signature.SecretSetting] {
				return nil, fmt.Errorf("webhook %q: secret_setting %q is not a secret-typed setting this package declares", d.Path, d.Signature.SecretSetting)
			}
		}
		if d.Signature.Scheme == SchemeHMACSHA256Timestamped {
			if strings.EqualFold(d.Signature.Header, "Content-Type") {
				return nil, fmt.Errorf("webhook %q: header %q is reserved under hmac-sha256-timestamped because Content-Type is signed input", d.Path, d.Signature.Header)
			}
			if !reHeaderName.MatchString(d.Signature.TimestampHeader) {
				return nil, fmt.Errorf("webhook %q: timestamp_header %q is not a header name", d.Path, d.Signature.TimestampHeader)
			}
			if strings.EqualFold(d.Signature.TimestampHeader, d.Signature.Header) {
				return nil, fmt.Errorf("webhook %q: timestamp_header %q must differ from header", d.Path, d.Signature.TimestampHeader)
			}
			if strings.EqualFold(d.Signature.TimestampHeader, "Content-Type") {
				return nil, fmt.Errorf("webhook %q: timestamp_header %q is reserved under hmac-sha256-timestamped because Content-Type is signed input", d.Path, d.Signature.TimestampHeader)
			}
			if d.Signature.DeliveryIDHeader != "" {
				if !reHeaderName.MatchString(d.Signature.DeliveryIDHeader) {
					return nil, fmt.Errorf("webhook %q: delivery_id_header %q is not a header name", d.Path, d.Signature.DeliveryIDHeader)
				}
				if strings.EqualFold(d.Signature.DeliveryIDHeader, d.Signature.Header) || strings.EqualFold(d.Signature.DeliveryIDHeader, d.Signature.TimestampHeader) {
					return nil, fmt.Errorf("webhook %q: delivery_id_header %q must differ from header and timestamp_header", d.Path, d.Signature.DeliveryIDHeader)
				}
				if strings.EqualFold(d.Signature.DeliveryIDHeader, "Content-Type") {
					return nil, fmt.Errorf("webhook %q: delivery_id_header %q is reserved under hmac-sha256-timestamped because Content-Type is signed input", d.Path, d.Signature.DeliveryIDHeader)
				}
			}
			if d.Signature.MaxSkewSeconds < 0 || d.Signature.MaxSkewSeconds > MaxWebhookMaxSkewSeconds {
				return nil, fmt.Errorf("webhook %q: max_skew_seconds must be 0..%d", d.Path, MaxWebhookMaxSkewSeconds)
			}
		} else {
			if d.Signature.TimestampHeader != "" {
				return nil, fmt.Errorf("webhook %q: timestamp_header belongs to hmac-sha256-timestamped only", d.Path)
			}
			if d.Signature.DeliveryIDHeader != "" {
				return nil, fmt.Errorf("webhook %q: delivery_id_header belongs to hmac-sha256-timestamped only", d.Path)
			}
			if d.Signature.MaxSkewSeconds != 0 {
				return nil, fmt.Errorf("webhook %q: max_skew_seconds belongs to hmac-sha256-timestamped only", d.Path)
			}
		}
		if d.MaxBodyBytes < 0 || d.MaxBodyBytes > MaxWebhookBytes {
			return nil, fmt.Errorf("webhook %q: max_body_bytes must be 0..%d", d.Path, MaxWebhookBytes)
		}
	}
	return decls, nil
}

func loadWebhooks(pkgPath string, res *packagefmt.Result, held map[string][]byte, m *packagefmt.Manifest, settings []SettingDecl) ([]WebhookDecl, error) {
	if _, present := res.FileDigests[WebhooksFile]; !present {
		return nil, nil
	}
	raw, err := loadVerifiedMember(pkgPath, res, held, WebhooksFile)
	if err != nil {
		return nil, err
	}
	var methods []string
	for _, decl := range append(append([]packagefmt.InterfaceDecl{}, m.Interfaces.Core...), m.Interfaces.Optional...) {
		methods = append(methods, decl.Methods...)
	}
	decls, err := ParseWebhooks(raw, methods, settings)
	if err != nil {
		return nil, &WebhooksError{PluginID: m.ID, Detail: err.Error()}
	}
	return decls, nil
}

func ToolNameFor(pluginID, method string) string {
	name, _ := toolName(pluginID, method)
	return name
}

func (ap *ActivePlugin) webhookURLs() map[string]any {
	if ap == nil || ap.webhookURL == nil {
		return nil
	}
	out := map[string]any{}
	for _, h := range ap.Webhooks {
		if u := ap.webhookURL(ap.ID, h.Path); u != "" {
			out[h.Path] = u
		}
	}
	return out
}
