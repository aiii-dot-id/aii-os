package genesis

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

var fixtureAllowed = testing.Testing

var ErrRing0NotPlatforms = errors.New("the constitution in this record is not the one the platform signed at its birth")

func Ring0Of(birth *ledger.Event, roots *rootlist.List) (rc *ring.RingContent, platformSigned bool, err error) {
	if birth == nil || birth.Type != ledger.EventRing0Genesis {
		return nil, false, fmt.Errorf("no ring0.genesis event found in ledger")
	}
	b, err := readBirth(birth.Payload)
	if err != nil {
		return nil, false, err
	}
	platformSigned, err = b.check(roots.Roots())
	if err != nil {
		return nil, false, err
	}
	return b.constitution(birth), platformSigned, nil
}

func LoadRing0(l *ledger.Ledger) (*ring.RingContent, error) {
	var birth *ledger.Event
	if err := ledger.Stream(l.Path(), func(evt *ledger.Event) error {
		if evt.Type != ledger.EventRing0Genesis {
			return nil
		}
		birth = CopyEvent(evt)
		return ledger.ErrStop
	}); err != nil {
		return nil, fmt.Errorf("cannot read ledger: %w", err)
	}
	if birth == nil {
		return nil, fmt.Errorf("no ring0.genesis event found in ledger")
	}
	b, err := readBirth(birth.Payload)
	if err != nil {
		return nil, err
	}
	return b.constitution(birth), nil
}

func CopyEvent(evt *ledger.Event) *ledger.Event {
	c := *evt
	c.Payload = append(json.RawMessage(nil), evt.Payload...)
	return &c
}

type birth map[string]json.RawMessage

func readBirth(raw json.RawMessage) (birth, error) {
	var b birth
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("%w: the birth record does not parse: %v", ErrRing0NotPlatforms, err)
	}
	return b, nil
}

func (b birth) str(key string) (string, error) {
	v, ok := b[key]
	if !ok || string(v) == "null" {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", fmt.Errorf("%w: %s is not a string", ErrRing0NotPlatforms, key)
	}
	return s, nil
}

func (b birth) constitution(evt *ledger.Event) *ring.RingContent {
	str := func(key string) string { s, _ := b.str(key); return s }
	return &ring.RingContent{
		Level:     ring.Ring0,
		Content:   str("ring0_content"),
		SignedBy:  str("fingerprint"),
		Signature: str("ring0_identity_sig"),
		SigAlg:    str("ring0_sig_alg"),
		Updated:   evt.Timestamp,
		SourceSeq: evt.Seq,
	}
}

func checkRing0PayloadUnder(raw json.RawMessage, roots []rootlist.Root) (bool, error) {
	b, err := readBirth(raw)
	if err != nil {
		return false, err
	}
	return b.check(roots)
}

func (b birth) check(roots []rootlist.Root) (platformSigned bool, err error) {
	refuse := func(format string, args ...any) (bool, error) {
		return false, fmt.Errorf("%w: %s", ErrRing0NotPlatforms, fmt.Sprintf(format, args...))
	}
	var m [4]string
	for i, key := range []string{"ring0_provenance", "ring0_bundle_b64", "ring0_bundle_payload_sha", "ring0_content"} {
		if m[i], err = b.str(key); err != nil {
			return false, err
		}
	}
	provenance, bundleB64, digest, content := m[0], m[1], m[2], m[3]
	if _, ok := b["ring0_provenance"]; ok && (provenance == "fixture" || provenance == "") && fixtureAllowed() {

		return false, nil
	}

	if bundleB64 == "" {
		return refuse("it keeps no platform bundle for its constitution, so the platform's signature on it cannot be checked")
	}
	if provenance != "platform_bundle" {
		return refuse("its provenance %q is not platform_bundle, beside the bundle it keeps", provenance)
	}
	bundle, err := base64.StdEncoding.DecodeString(bundleB64)
	if err != nil {
		return refuse("its bundle is not base64: %v", err)
	}
	payload, err := verifyUnderListed(bundle, roots)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrRing0NotPlatforms, err)
	}
	var envMeta struct {
		PayloadSHA256 string `json:"payload_sha256"`
	}
	if err := sigenvelope.Decode(bundle, &envMeta); err != nil {
		return refuse("its bundle's envelope does not read: %v", err)
	}
	if digest != envMeta.PayloadSHA256 {
		return refuse("the digest it keeps (%q) is not its bundle's (%q)", digest, envMeta.PayloadSHA256)
	}
	if err := lawsAre(payload, content); err != nil {
		return false, err
	}
	return true, nil
}

func lawsAre(payload json.RawMessage, content string) error {
	var p struct {
		Laws *string `json:"laws"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("%w: its bundle's payload does not parse: %v", ErrRing0NotPlatforms, err)
	}
	if p.Laws == nil || *p.Laws == "" || *p.Laws != content {
		return fmt.Errorf("%w: the record's constitution differs from the one its bundle signs", ErrRing0NotPlatforms)
	}
	return nil
}

func verifyUnderListed(bundle []byte, roots []rootlist.Root) (json.RawMessage, error) {
	var last error
	for _, root := range roots {
		payload, err := sigenvelope.VerifyPayload(bundle, root.Env, "ring0.bundle", crypto.ProfileRoot)
		if err == nil {
			return payload, nil
		}
		last = err
	}
	return nil, fmt.Errorf("its bundle verifies under no root this binary lists: %w", last)
}
