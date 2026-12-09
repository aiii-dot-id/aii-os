package ledger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	IdentityNameSchemaV1              = "aii.identity_name.v1"
	IdentityNameBasisConversationTurn = "conversation_turn"
	IdentityNameMaxBytes              = 256
	IdentityNameMaxRunes              = 64
)

type IdentityNameRecord struct {
	Schema  string `json:"schema"`
	Name    string `json:"name"`
	Turn    uint64 `json:"turn"`
	Excerpt string `json:"excerpt"`
	Basis   string `json:"basis"`
}

func ValidateIdentityName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("identity_name must not be empty")
	}
	if strings.EqualFold(name, historicalNoName) {
		return "", fmt.Errorf("identity_name %q is the historical no-name sentinel and cannot be recorded as a name", historicalNoName)
	}
	if len(name) > IdentityNameMaxBytes {
		return "", fmt.Errorf("identity_name exceeds %d bytes", IdentityNameMaxBytes)
	}
	if utf8.RuneCountInString(name) > IdentityNameMaxRunes {
		return "", fmt.Errorf("identity_name exceeds %d runes", IdentityNameMaxRunes)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("identity_name contains a control character")
		}
		if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return "", fmt.Errorf("identity_name contains a bidirectional override character")
		}
	}
	return name, nil
}

func isIdentityNameRecordV1(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return false
	}
	rawSchema, ok := obj["schema"]
	if !ok {
		return false
	}
	var schema string
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		return false
	}
	return schema == IdentityNameSchemaV1
}

func HasIdentityNameRecord(payload []byte) bool {
	raw, present, _ := ExtractIdentityNameRecord(payload)
	return present && isIdentityNameRecordV1(raw)
}

func ExtractIdentityNameRecord(payload []byte) (json.RawMessage, bool, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(payload, &members); err != nil || members == nil {
		return nil, false, fmt.Errorf("parse relationship payload: %w", err)
	}
	raw, ok := members["identity_name_record"]
	if !ok {
		return nil, false, nil
	}
	return raw, true, nil
}

func ParseIdentityNameRecord(raw json.RawMessage) (IdentityNameRecord, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record must be an object, not null")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil || fields == nil {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record must be a JSON object")
	}
	schema, err := decodeStrictString(fields, "schema")
	if err != nil {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record.schema: %w", err)
	}
	if schema != IdentityNameSchemaV1 {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record unsupported schema %q", schema)
	}
	for k := range fields {
		switch k {
		case "schema", "name", "turn", "excerpt", "basis":
		default:
			return IdentityNameRecord{}, fmt.Errorf("identity_name_record has unknown member %q", k)
		}
	}
	rawName, err := decodeStrictString(fields, "name")
	if err != nil {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record.name: %w", err)
	}
	name, err := ValidateIdentityName(rawName)
	if err != nil {
		return IdentityNameRecord{}, err
	}
	turn, err := decodeStrictPositiveUint64(fields, "turn")
	if err != nil {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record.turn: %w", err)
	}
	excerpt, err := decodeStrictString(fields, "excerpt")
	if err != nil {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record.excerpt: %w", err)
	}
	if excerpt == "" {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record.excerpt must not be empty")
	}
	basis, err := decodeStrictString(fields, "basis")
	if err != nil {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record.basis: %w", err)
	}
	if basis != IdentityNameBasisConversationTurn {
		return IdentityNameRecord{}, fmt.Errorf("identity_name_record.basis must be %q (got %q)", IdentityNameBasisConversationTurn, basis)
	}
	return IdentityNameRecord{
		Schema:  schema,
		Name:    name,
		Turn:    turn,
		Excerpt: excerpt,
		Basis:   basis,
	}, nil
}

func CheckIdentityNameCitation(rec IdentityNameRecord, outerTurn uint64, outerExcerpt string) error {
	if rec.Turn != outerTurn {
		return fmt.Errorf("identity_name_record.turn (%d) disagrees with operator_approval_turn (%d)", rec.Turn, outerTurn)
	}
	if rec.Excerpt != outerExcerpt {
		return fmt.Errorf("identity_name_record.excerpt disagrees with operator_approval_excerpt")
	}
	return nil
}

func decodeStrictString(fields map[string]json.RawMessage, key string) (string, error) {
	raw, ok := fields[key]
	if !ok {
		return "", fmt.Errorf("missing")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", fmt.Errorf("null")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("must be a string")
	}
	return s, nil
}

func decodeStrictPositiveUint64(fields map[string]json.RawMessage, key string) (uint64, error) {
	raw, ok := fields[key]
	if !ok {
		return 0, fmt.Errorf("missing")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, fmt.Errorf("null")
	}
	if trimmed[0] == '"' || trimmed[0] == '-' {
		return 0, fmt.Errorf("must be a positive integer")
	}
	n, err := strconv.ParseUint(string(trimmed), 10, 64)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("must be a positive integer")
	}
	return n, nil
}

type IdentityNameScanner struct {
	sawBirth       bool
	birthRead      bool
	name           string
	unread         bool
	unreadWhy      string
	heldRole       map[string]string
	activeOperator string
	superseded     map[string]bool
}

func (s *IdentityNameScanner) Feed(typ EventType, payload []byte) {
	switch typ {
	case EventRing0Genesis:
		if s.sawBirth {
			return
		}
		s.sawBirth = true
		n, ok := BirthNameOf(payload)
		if !ok {
			s.latchUnread("its birth's name could not be read")
			return
		}
		s.birthRead = true
		s.name = n
	case EventRelationshipUpsert:
		s.feedRelationship(payload)
	}
}

func (s *IdentityNameScanner) feedRelationship(payload []byte) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(payload, &members); err != nil || members == nil {
		s.latchUnread("a relationship record could not be read")
		return
	}
	var id, payloadRole, supersedes string
	if raw, ok := members["id"]; ok {
		_ = json.Unmarshal(raw, &id)
	}
	if raw, ok := members["counterpart_role"]; ok {
		_ = json.Unmarshal(raw, &payloadRole)
	}
	if raw, ok := members["supersedes"]; ok {
		_ = json.Unmarshal(raw, &supersedes)
	}
	if id == "" {
		if raw, has := members["identity_name_record"]; has && isIdentityNameRecordV1(raw) {
			s.latchUnread("identity_name_record on relationship without id")
		}
		return
	}
	if s.heldRole == nil {
		s.heldRole = map[string]string{}
	}
	role, known := s.heldRole[id]
	if !known {
		role = payloadRole
		if role == "" {
			role = "operator"
		}
		s.heldRole[id] = role
	}
	if role != "operator" {
		return
	}
	if s.superseded == nil {
		s.superseded = map[string]bool{}
	}
	if s.activeOperator == "" {
		if !s.superseded[id] {
			s.activeOperator = id
		}
	} else if id != s.activeOperator {
		if supersedes != "" && supersedes == s.activeOperator && !s.superseded[id] {
			s.superseded[s.activeOperator] = true
			s.activeOperator = id
		}
	}
	if id != s.activeOperator {
		return
	}
	rawEnv, hasEnv := members["identity_name_record"]
	if !hasEnv || !isIdentityNameRecordV1(rawEnv) {
		return
	}
	rec, err := ParseIdentityNameRecord(rawEnv)
	if err != nil {
		s.latchUnread(err.Error())
		return
	}
	outerTurn, err := decodeStrictPositiveUint64(members, "operator_approval_turn")
	if err != nil {
		s.latchUnread(fmt.Sprintf("operator_approval_turn: %v", err))
		return
	}
	outerExcerpt, err := decodeStrictString(members, "operator_approval_excerpt")
	if err != nil {
		s.latchUnread(fmt.Sprintf("operator_approval_excerpt: %v", err))
		return
	}
	if err := CheckIdentityNameCitation(rec, outerTurn, outerExcerpt); err != nil {
		s.latchUnread(err.Error())
		return
	}
	if !s.unread {
		s.name = rec.Name
	}
}

func (s *IdentityNameScanner) latchUnread(why string) {
	if !s.unread {
		s.unread = true
		s.unreadWhy = why
	}
}

func (s *IdentityNameScanner) Result() (name string, read bool) {
	if s.unread {
		return "", false
	}
	if !s.sawBirth {
		return "", true
	}
	if !s.birthRead {
		return "", false
	}
	return s.name, true
}

func (s *IdentityNameScanner) Why() string {
	return s.unreadWhy
}
