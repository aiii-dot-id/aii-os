package secretscreen

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

type rule int

const (
	screens rule = iota
	refuses
	exempt
)

var genesisFields = map[string]rule{
	"ring0_content":            refuses,
	"ring0_provenance":         refuses,
	"ring0_bundle_b64":         refuses,
	"ring0_sig_alg":            refuses,
	"public_key_alg":           refuses,
	"ring0_bundle_payload_sha": exempt,
	"ring0_identity_sig":       exempt,
	"public_key":               exempt,
	"fingerprint":              exempt,
}

var (
	receiptMembers = map[string]bool{"receipt": true, "receipt_before_rewrap": true}
	witnessMachine = map[string]bool{
		"previous_witnessed_ledger_hash": true,
		"ledger_hash":                    true,
		"witness_key_id":                 true,
		"witness_sig_b64":                true,
		"context_sha256":                 true,
	}
)

func ruleFor(t ledger.EventType, path []step, isKey bool) rule {
	if len(path) == 0 || path[0].elem {
		return screens
	}
	top := path[0].member
	if len(path) == 1 && !isKey && top == "model_id" {
		return refuses
	}
	switch t {
	case ledger.EventRing0Genesis:
		if r, ok := genesisFields[top]; ok && len(path) == 1 && !isKey {
			return r
		}
	case ledger.EventSystemWitnessed:

		if top == "successor_commitment" && len(path) == 1 && !isKey {
			return exempt
		}
		if receiptMembers[top] {
			if len(path) == 1 && isKey {
				return screens
			}
			if len(path) == 2 && !isKey && !path[1].elem && witnessMachine[path[1].member] {
				return exempt
			}
			return refuses
		}
	}
	return screens
}

func fieldName(t ledger.EventType, path []step, isKey bool) string {
	if len(path) == 0 {
		return "the payload"
	}
	var b strings.Builder
	var names []string
	declared := true
	for i, s := range path {
		if s.elem {
			fmt.Fprintf(&b, "[%d]", s.index)
			continue
		}
		names = append(names, s.member)
		if i > 0 {
			b.WriteByte('.')
		}
		if declared && ledger.DeclaresMember(t, names) {
			b.WriteString(s.member)
			continue
		}
		declared = false
		fmt.Fprintf(&b, "#%d", s.index)
	}
	if isKey {
		return "the name of " + b.String()
	}
	return b.String()
}

func article(k Kind) string {
	if strings.ContainsRune("aeiou", rune(string(k)[0])) {
		return "an"
	}
	return "a"
}

type accessCodeDigest struct {
	hash      [sha256.Size]byte
	normRunes int
	active    bool
}

type HeldSet struct {
	values     []string
	accessCode accessCodeDigest
}

func Held(values ...string) HeldSet {
	var out []string
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return HeldSet{values: out}
}

func (h HeldSet) WithAccessCodeDigest(hash [sha256.Size]byte, normRunes int) HeldSet {
	if normRunes < minHeldAnywhere {
		return h
	}
	h.accessCode = accessCodeDigest{hash: hash, normRunes: normRunes, active: true}
	return h
}

func (h HeldSet) Len() int { return len(h.values) }
