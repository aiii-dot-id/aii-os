package broker

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

type bufferedPayload struct {
	kind, encoding string
	fields         map[string]any
	data           []byte
}

const opaqueEncoding = "opaque-v1"
const reasonResultEncoding = "RESULT_ENCODING_UNSUPPORTED"

func (p bufferedPayload) prepare(operation string, o *outcome) (string, error) {

	oversized := len(o.operationResult) > maxOperationResultBytes
	if !oversized && utf8.Valid(p.data) && withinBBBDomain(o.operationResult, 1) {
		return "", nil
	}

	fields := p.fields
	field := "body"
	if p.kind == "kv_value" {
		field = "value"
	}
	delete(fields, field)
	metadata, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	if !withinBBBDomain(metadata, 1) {
		return "", fmt.Errorf("broker: invalid buffered result metadata")
	}
	if p.encoding == opaqueEncoding && base64.StdEncoding.EncodedLen(len(p.data)) <= maxOperationResultBytes {
		fields["result_encoding"] = opaqueEncoding
		fields["data_kind"] = p.kind
		fields["data_b64"] = base64.StdEncoding.EncodeToString(p.data)
		fields["bytes"] = len(p.data)
		encoded, err := json.Marshal(fields)
		if err != nil {
			return "", err
		}
		if len(encoded) <= maxOperationResultBytes {
			o.operationResult = encoded
			return "", nil
		}
	}

	reason := reasonResultEncoding
	detail := "the requested result encoding cannot carry the payload"
	if oversized || p.encoding == opaqueEncoding {
		reason = reasonNetResponseTooBig
		detail = "the buffered result exceeds the plugin frame budget"
	}
	fields["delivery_error"] = reason
	metadata, err = json.Marshal(fields)
	if err != nil {
		return "", err
	}
	if len(metadata) > maxOperationResultBytes {

		small := map[string]any{"delivery_error": reason}
		if status, ok := fields["http_status"]; ok {
			small["http_status"] = status
		}
		metadata, err = json.Marshal(small)
		if err != nil {
			return "", err
		}
	}
	o.operationResult = metadata
	if o.detail != "" {
		o.detail += "; "
	}
	o.detail += detail
	if p.encoding != opaqueEncoding && o.status == statusSucceeded && o.effect == EffectPerformed && p.kind == "http_body" && opMutates(operation) {

		return reasonNetEffectUnknown, nil
	}
	return reason, nil
}

func withinBBBDomain(raw []byte, enclosing int) bool {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	complete := false
	for {
		tok, err := d.ReadToken()
		if err == io.EOF {
			return complete
		}
		if err != nil || complete || d.StackDepth()+enclosing > 64 {
			return false
		}
		switch tok.Kind() {
		case '"':
			if strings.ContainsRune(tok.String(), 0) {
				return false
			}
		case '0':
			if !bbbNumber(tok.String()) {
				return false
			}
		}
		complete = d.StackDepth() == 0
	}
}

func bbbNumber(s string) bool {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) {
		return false
	}
	s = strings.TrimPrefix(s, "-")
	exp := 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exp, err = strconv.Atoi(s[i+1:])
		if err != nil {
			return false
		}
		s = s[:i]
	}
	whole, frac, _ := strings.Cut(s, ".")
	digits := strings.TrimLeft(whole+frac, "0")
	if len(digits) == 0 {
		return true
	}
	sig := strings.TrimRight(digits, "0")
	pivot := len(frac) - (len(digits) - len(sig))
	if exp < pivot {
		return true
	}
	const limit = "9007199254740991"
	if len(sig) > len(limit) || exp > pivot+len(limit)-len(sig) {
		return false
	}
	places := len(sig) + exp - pivot
	return places < len(limit) || sig+strings.Repeat("0", len(limit)-len(sig)) <= limit
}
