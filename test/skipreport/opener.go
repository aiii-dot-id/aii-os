//go:build unix

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
)

type Want interface{ want() }

type digestWant string

type limitWant string

type recordWant struct{ g Grammar }

func (digestWant) want() {}
func (limitWant) want()  {}
func (recordWant) want() {}

func Digest(sha256hex string) Want { return digestWant(sha256hex) }

func Tree() Want { return limitWant("TREE") }

func WeightsLogs() Want { return limitWant("G5") }

type Grammar struct {
	name  string
	max   int
	match func([]byte) error
}

var JobRecord = Grammar{name: "job record", max: 69, match: matchJobRecord}

func matchJobRecord(b []byte) error {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return errors.New("it does not end with a newline")
	}
	line := string(b[:len(b)-1])
	sp := -1
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' {
			if sp >= 0 {
				return errors.New("it holds more than two fields")
			}
			sp = i
		}
	}
	if sp < 0 {
		return errors.New("it holds no digest")
	}
	rc, sum := line[:sp], line[sp+1:]
	n, err := strconv.Atoi(rc)
	if err != nil || n < 0 || n > 255 || strconv.Itoa(n) != rc {
		return errors.New("its exit is not a decimal from 0 to 255")
	}
	if !isHex64(sum) {
		return errors.New("its digest is not 64 lowercase hex characters")
	}
	return nil
}

var RunRecord = Grammar{name: "run record", max: 512, match: matchRunRecord}

func matchRunRecord(b []byte) error {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return errors.New("it does not end with a newline")
	}
	keys := []string{"aii run record 1", "folder", "machine", "fs-type", "fs-dev", "boot"}
	line, i := 0, 0
	for start := 0; start < len(b); start = i + 1 {
		for i = start; b[i] != '\n'; i++ {
		}
		if line >= len(keys) {
			return errors.New("it holds more than six lines")
		}
		text := string(b[start:i])
		if line == 0 {
			if text != keys[0] {
				return errors.New("its first line is not a run record's")
			}
			line++
			continue
		}
		value, ok := cutPrefix(text, keys[line]+" ")
		if !ok || value == "" {
			return fmt.Errorf("its line %d is not its %s", line+1, keys[line])
		}
		for j := 0; j < len(value); j++ {
			c := value[j]
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c == ':' || c == '-') {
				return fmt.Errorf("its %s holds a byte that is not of a value", keys[line])
			}
		}
		line++
	}
	if line != len(keys) {
		return errors.New("it holds fewer than six lines")
	}
	return nil
}

func cutPrefix(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || s[:len(prefix)] != prefix {
		return "", false
	}
	return s[len(prefix):], true
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

type File struct {
	bytes []byte
	id    fileID
}

func (f File) Bytes() []byte { return f.bytes }

func Same(a, b File) bool { return sameID(a.id, b.id) }

type refusal struct {
	path, why string
	err       error
}

func (r *refusal) Error() string {
	if r.err != nil {
		return fmt.Sprintf("%s: %s: %v", r.path, r.why, r.err)
	}
	return fmt.Sprintf("%s: %s", r.path, r.why)
}

func (r *refusal) Unwrap() error { return r.err }

func refuse(path, why string, err error) error { return &refusal{path: path, why: why, err: err} }

func Read(path string, want Want) (File, error) {
	limit := -1
	switch w := want.(type) {
	case nil:
		return File{}, refuse(path, "no want was given", nil)
	case digestWant:
		if !isHex64(string(w)) {
			return File{}, refuse(path, "the digest wanted is not 64 lowercase hex characters", nil)
		}
	case recordWant:
		if w.g.match == nil || w.g.max <= 0 {
			return File{}, refuse(path, "the record grammar is not one of this package's", nil)
		}
		limit = w.g.max
	case limitWant:
	default:
		return File{}, refuse(path, "the want is not one of this package's", nil)
	}
	b, id, err := readOnce(path, limit)
	if err != nil {
		return File{}, err
	}
	switch w := want.(type) {
	case digestWant:
		got := sha256.Sum256(b)
		if hex.EncodeToString(got[:]) != string(w) {
			return File{}, refuse(path, fmt.Sprintf("its digest is %x, not %s", got, string(w)), nil)
		}
	case recordWant:
		if err := w.g.match(b); err != nil {
			return File{}, refuse(path, fmt.Sprintf("its %d bytes are not a %s: %v", len(b), w.g.name, err), nil)
		}
	}
	return File{bytes: b, id: id}, nil
}

const MaxBytes = 256 << 20
