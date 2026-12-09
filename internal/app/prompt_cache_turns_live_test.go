package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
)

type m3Attempt struct {
	n      int
	turn   string
	digest [32]byte
	cause  error
}

type m3Attempts struct {
	mu    sync.Mutex
	byReq map[*http.Request]int
	list  []*m3Attempt
	hold  map[int]chan struct{}
	route map[int]*url.URL
}

func newM3Attempts() *m3Attempts {
	return &m3Attempts{byReq: map[*http.Request]int{}, hold: map[int]chan struct{}{}, route: map[int]*url.URL{}}
}

func (r *m3Attempts) transport(relay *url.URL) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = func(req *http.Request) (*url.URL, error) {
		r.mu.Lock()
		n, seen := r.byReq[req]
		if !seen {
			n = len(r.list) + 1
			r.byReq[req] = n
			r.list = append(r.list, &m3Attempt{n: n, turn: interaction.TurnID(req.Context()), digest: m3BodyDigest(req)})
		}
		hold, route := r.hold[n], r.route[n]
		r.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-req.Context().Done():
				cause := context.Cause(req.Context())
				r.mu.Lock()
				r.list[n-1].cause = cause
				r.mu.Unlock()
				return nil, cause
			}
		}
		u := *relay
		if route != nil {
			u = *route
		}
		u.User = url.User("attempt-" + strconv.Itoa(n))
		return &u, nil
	}
	return t
}

func (r *m3Attempts) snapshot() []m3Attempt {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]m3Attempt, len(r.list))
	for i, a := range r.list {
		out[i] = *a
	}
	return out
}

func m3BodyDigest(req *http.Request) [32]byte {
	if req.GetBody == nil {
		return sha256.Sum256(nil)
	}
	rc, err := req.GetBody()
	if err != nil {
		return sha256.Sum256(nil)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return sha256.Sum256(b)
}

func m3AttemptOf(r *http.Request) (int, bool) {
	h := r.Header.Get("Proxy-Authorization")
	r.Header.Del("Proxy-Authorization")
	enc, ok := strings.CutPrefix(h, "Basic ")
	if !ok {
		return 0, false
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return 0, false
	}
	user, _, _ := strings.Cut(string(raw), ":")
	n, err := strconv.Atoi(strings.TrimPrefix(user, "attempt-"))
	if err != nil || !strings.HasPrefix(user, "attempt-") || n < 1 {
		return 0, false
	}
	return n, true
}

type m3Arrival struct {
	n      int
	digest [32]byte
}

func m3Join(attempts []m3Attempt, arrivals []m3Arrival) (canceled []int, problems []string) {
	seen := map[int]bool{}
	for _, a := range arrivals {
		switch {
		case a.n < 1 || a.n > len(attempts):
			problems = append(problems, fmt.Sprintf("an arrival names attempt %d, which was never dispatched", a.n))
		case seen[a.n]:
			problems = append(problems, fmt.Sprintf("attempt %d arrived twice", a.n))
		case attempts[a.n-1].digest != a.digest:
			problems = append(problems, fmt.Sprintf("attempt %d arrived with a body it was not dispatched with", a.n))
		}
		seen[a.n] = true
	}
	for _, at := range attempts {
		if seen[at.n] {
			continue
		}
		if at.cause != nil && errors.Is(at.cause, conversation.StoppedByOperator) {
			canceled = append(canceled, at.n)
			continue
		}
		problems = append(problems, fmt.Sprintf("attempt %d was dispatched and not arrived (%v)", at.n, at.cause))
	}
	return canceled, problems
}

func m3PairKinds(turns []string) []string {
	out := make([]string, len(turns))
	for i := 1; i < len(turns); i++ {
		if turns[i] == turns[i-1] {
			out[i] = "same"
		} else {
			out[i] = "cross"
		}
	}
	return out
}

func m3Opening(part []byte) (string, bool) {
	enc, _ := json.Marshal("\n\n" + conversation.TurnOpen)
	marker := bytes.Trim(enc, `"`)
	k := bytes.Index(part, marker)
	if k < 0 {
		return "", false
	}
	return string(part[:k]), true
}
