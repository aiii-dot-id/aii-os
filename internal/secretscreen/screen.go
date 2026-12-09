package secretscreen

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

type Kind string

const (
	KindAPIKey     Kind = "api key"
	KindPrivateKey Kind = "private key"
	KindBearer     Kind = "bearer token"
	KindCard       Kind = "card number"
	KindHeld       Kind = "held secret"
)

func Marker(k Kind) string { return "[secret removed: " + string(k) + "]" }

type Hit struct {
	Field string
	Kind  Kind
}

var ErrRefused = errors.New("refused before it was signed")

type RefusedError struct {
	Field string
	Kind  Kind
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("refused before it was signed: %s %s in %s, a field that is never rewritten", article(e.Kind), e.Kind, e.Field)
}

func (e *RefusedError) Is(target error) bool { return target == ErrRefused }

const minHeldAnywhere = 12

func (h Hit) String() string { return article(h.Kind) + " " + string(h.Kind) + " in " + h.Field }

func Sentence(h Hit) string {
	return "Removed before it was signed: " + h.String() + ". The record shows the marker in its place."
}

func Screen(eventType ledger.EventType, canonical []byte, held HeldSet) ([]byte, []Hit, error) {
	dec := json.NewDecoder(bytes.NewReader(canonical))
	dec.UseNumber()
	w := walker{dec: dec, event: eventType, held: held.values, accessCode: held.accessCode}
	var out bytes.Buffer
	if err := w.value(&out, nil); err != nil {
		return nil, nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, nil, fmt.Errorf("secret screen: the payload is not one JSON value")
	}
	if len(w.hits) == 0 {
		return canonical, nil, nil
	}
	again, err := canonicaljson.CanonicalizeV1(out.Bytes())
	if err != nil {
		return nil, nil, fmt.Errorf("secret screen: the screened payload is not canonical: %w", err)
	}
	return again, w.hits, nil
}

func Find(eventType ledger.EventType, payload []byte, held HeldSet) (removed, kept []Hit, err error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	w := walker{dec: dec, event: eventType, held: held.values, accessCode: held.accessCode, report: true}
	var out bytes.Buffer
	if err := w.value(&out, nil); err != nil {
		return nil, nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, nil, fmt.Errorf("secret screen: the payload is not one JSON value")
	}
	return w.hits, w.kept, nil
}

type step struct {
	member string
	index  int
	elem   bool
}

type walker struct {
	dec        *json.Decoder
	event      ledger.EventType
	held       []string
	accessCode accessCodeDigest
	hits       []Hit

	report bool
	kept   []Hit
}

func (w *walker) value(out *bytes.Buffer, path []step) error {
	tok, err := w.dec.Token()
	if err != nil {
		return fmt.Errorf("secret screen: %w", err)
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			return w.object(out, path)
		case '[':
			return w.array(out, path)
		}
		return fmt.Errorf("secret screen: unexpected %q", v)
	case string:
		s, err := w.text(v, path, false)
		if err != nil {
			return err
		}
		return writeString(out, s)
	case json.Number:
		return w.number(out, v, path)
	case bool:
		if v {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case nil:
		out.WriteString("null")
	default:
		return fmt.Errorf("secret screen: unexpected token %T", tok)
	}
	return nil
}

func (w *walker) object(out *bytes.Buffer, path []step) error {

	type member struct {
		name    string
		changed bool
		value   []byte
	}
	var members []member
	for i := 0; w.dec.More(); i++ {
		keyTok, err := w.dec.Token()
		if err != nil {
			return fmt.Errorf("secret screen: %w", err)
		}
		key, _ := keyTok.(string)
		here := append(append([]step(nil), path...), step{member: key, index: i})
		screened, err := w.text(key, here, true)
		if err != nil {
			return err
		}
		var value bytes.Buffer
		if err := w.value(&value, here); err != nil {
			return err
		}
		members = append(members, member{name: screened, changed: screened != key, value: value.Bytes()})
	}
	if _, err := w.dec.Token(); err != nil {
		return fmt.Errorf("secret screen: %w", err)
	}
	taken := map[string]bool{}
	for _, m := range members {
		if !m.changed {
			taken[m.name] = true
		}
	}
	for i := range members {
		if !members[i].changed {
			continue
		}
		base, name := members[i].name, members[i].name
		for n := 2; taken[name]; n++ {
			name = fmt.Sprintf("%s#%d", base, n)
		}
		taken[name] = true
		members[i].name = name
	}
	out.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := writeString(out, m.name); err != nil {
			return err
		}
		out.WriteByte(':')
		out.Write(m.value)
	}
	out.WriteByte('}')
	return nil
}

func (w *walker) array(out *bytes.Buffer, path []step) error {
	out.WriteByte('[')
	for i := 0; w.dec.More(); i++ {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := w.value(out, append(append([]step(nil), path...), step{index: i, elem: true})); err != nil {
			return err
		}
	}
	if _, err := w.dec.Token(); err != nil {
		return fmt.Errorf("secret screen: %w", err)
	}
	out.WriteByte(']')
	return nil
}

func (w *walker) text(s string, path []step, isKey bool) (string, error) {
	rule := ruleFor(w.event, path, isKey)
	if rule == exempt {
		return s, nil
	}
	spans := w.find(s, rule == refuses)
	if len(spans) == 0 {
		return s, nil
	}
	field := fieldName(w.event, path, isKey)
	if rule == refuses {
		if w.report {
			for _, sp := range spans {
				w.kept = append(w.kept, Hit{Field: field, Kind: sp.kind})
			}
			return s, nil
		}
		return "", &RefusedError{Field: field, Kind: spans[0].kind}
	}
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		b.WriteString(s[last:sp.i])
		b.WriteString(Marker(sp.kind))
		last = sp.j
		w.hits = append(w.hits, Hit{Field: field, Kind: sp.kind})
	}
	b.WriteString(s[last:])
	return b.String(), nil
}

type span struct {
	i, j int
	kind Kind
}

func (w *walker) find(s string, whole bool) []span {
	var found []span
	for _, h := range w.held {
		if whole && s == h {
			found = append(found, span{0, len(s), KindHeld})
			continue
		}
		if len(h) < minHeldAnywhere {
			continue
		}
		for from := 0; ; {
			k := strings.Index(s[from:], h)
			if k < 0 {
				break
			}
			found = append(found, span{from + k, from + k + len(h), KindHeld})
			from += k + len(h)
		}
	}
	for _, sh := range shapes {
		for _, c := range sh.candidates(s) {
			if sh.bounded && !standsAlone(s, c[0], c[1]) {
				continue
			}
			found = append(found, span{c[0], c[1], sh.kind})
		}
	}
	if w.accessCode.active {
		found = append(found, w.findAccessCodeSpans(s)...)
	}
	if len(found) == 0 {
		return nil
	}

	sort.Slice(found, func(a, b int) bool {
		if found[a].i != found[b].i {
			return found[a].i < found[b].i
		}
		return found[a].j > found[b].j
	})
	merged := []span{found[0]}
	for _, sp := range found[1:] {
		last := &merged[len(merged)-1]
		if sp.i < last.j {
			if sp.j > last.j {
				last.j = sp.j
			}
			continue
		}
		merged = append(merged, sp)
	}
	return merged
}

func (w *walker) findAccessCodeSpans(s string) []span {
	n := w.accessCode.normRunes
	if !w.accessCode.active || n < minHeldAnywhere || len(s) < n {
		return nil
	}
	type keptRune struct {
		start int
		end   int
		nr    rune
	}
	ring := make([]keptRune, n)
	buf := make([]byte, 0, n*utf8.UTFMax)
	var out []span
	count := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case ' ', '-', '\t':
			i += size
			continue
		}
		nr := unicode.ToUpper(r)
		switch nr {
		case 'O':
			nr = '0'
		case 'I', 'L':
			nr = '1'
		}
		ring[count%n] = keptRune{start: i, end: i + size, nr: nr}
		count++
		i += size
		if count < n {
			continue
		}
		oldest := count % n
		newest := (count - 1) % n
		buf = buf[:0]
		for k := 0; k < n; k++ {
			buf = utf8.AppendRune(buf, ring[(oldest+k)%n].nr)
		}
		sum := sha256.Sum256(buf)
		if subtle.ConstantTimeCompare(sum[:], w.accessCode.hash[:]) == 1 {
			sp := span{i: ring[oldest].start, j: ring[newest].end, kind: KindHeld}
			if len(out) > 0 && sp.i < out[len(out)-1].j {
				if sp.j > out[len(out)-1].j {
					out[len(out)-1].j = sp.j
				}
			} else {
				out = append(out, sp)
			}
		}
	}
	return out
}

func (w *walker) number(out *bytes.Buffer, n json.Number, path []step) error {
	raw := n.String()
	rule := ruleFor(w.event, path, false)
	if rule != exempt && w.accessCode.active && len(w.findAccessCodeSpans(raw)) > 0 {
		field := fieldName(w.event, path, false)
		if rule == refuses {
			if w.report {
				w.kept = append(w.kept, Hit{Field: field, Kind: KindHeld})
				out.WriteString(raw)
				return nil
			}
			return &RefusedError{Field: field, Kind: KindHeld}
		}
		w.hits = append(w.hits, Hit{Field: field, Kind: KindHeld})
		return writeString(out, Marker(KindHeld))
	}
	for i := 0; i < len(raw); i++ {
		if !isDigit(raw[i]) {
			out.WriteString(raw)
			return nil
		}
	}
	if rule == exempt || !isCardNumber(raw) {
		out.WriteString(raw)
		return nil
	}
	field := fieldName(w.event, path, false)
	if rule == refuses {
		if w.report {
			w.kept = append(w.kept, Hit{Field: field, Kind: KindCard})
			out.WriteString(raw)
			return nil
		}
		return &RefusedError{Field: field, Kind: KindCard}
	}
	w.hits = append(w.hits, Hit{Field: field, Kind: KindCard})
	return writeString(out, Marker(KindCard))
}

func writeString(out *bytes.Buffer, s string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("secret screen: %w", err)
	}
	out.Write(b)
	return nil
}
