package testnet

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

type SourcePair struct {
	Family        string
	Listen, Other netip.Addr
}

func SourcePairs() (pairs []SourcePair, missing []string) {
	four := SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1"), Other: netip.MustParseAddr("127.0.0.2")}
	if err := four.prove(); err != nil {
		missing = append(missing, fmt.Sprintf("IPv4 (127.0.0.1 and 127.0.0.2): %v", err))
	} else {
		pairs = append(pairs, four)
	}
	six := SourcePair{Family: "IPv6", Listen: netip.IPv6Loopback()}
	other, err := loopbackLinkLocal()
	if err == nil {
		six.Other = other
		err = six.prove()
	}
	if err != nil {
		missing = append(missing, fmt.Sprintf("IPv6 (::1 and a link-local address of a loopback interface): %v", err))
	} else {
		pairs = append(pairs, six)
	}
	return pairs, missing
}

func (p SourcePair) String() string {
	return fmt.Sprintf("%s: listening on %s, connecting from %s and %s", p.Family, p.Listen, p.Listen, p.Other)
}

func TCPAddr(a netip.Addr) *net.TCPAddr { return &net.TCPAddr{IP: a.AsSlice(), Zone: a.Zone()} }

func (p SourcePair) prove() error {
	l, err := net.ListenTCP("tcp", TCPAddr(p.Listen))
	if err != nil {
		return err
	}
	defer l.Close()
	d := net.Dialer{Timeout: 2 * time.Second, LocalAddr: TCPAddr(p.Other)}
	c, err := d.Dial("tcp", l.Addr().String())
	if err != nil {
		return err
	}
	defer c.Close()
	_ = l.SetDeadline(time.Now().Add(2 * time.Second))
	in, err := l.Accept()
	if err != nil {
		return err
	}
	defer in.Close()
	if from := in.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().WithZone(""); from != p.Other.WithZone("") {
		return fmt.Errorf("the connection from %s arrived from %s", p.Other, from)
	}
	return nil
}

func loopbackLinkLocal() (netip.Addr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, err
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback == 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if ip, ok := netip.AddrFromSlice(ipnet.IP); ok && ip.Is6() && !ip.Is4In6() && ip.IsLinkLocalUnicast() {
				return ip.WithZone(iface.Name), nil
			}
		}
	}
	return netip.Addr{}, fmt.Errorf("no loopback interface has a link-local IPv6 address")
}

func (p SourcePair) Serve(h http.Handler) (url string, stop func()) {
	l, err := net.ListenTCP("tcp", TCPAddr(p.Listen))
	if err != nil {
		panic(fmt.Sprintf("testnet: listen on %s: %v", p.Listen, err))
	}
	srv := httptest.NewUnstartedServer(h)
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	return srv.URL, srv.Close
}

type TokenStandIn struct {
	mu    sync.Mutex
	bound map[string]netip.Addr
	seen  []Seen
}

type Seen struct {
	What    string
	From    netip.Addr
	Verdict string
}

func (s Seen) String() string { return s.What + " from " + s.From.String() + ": " + s.Verdict }

func (s *TokenStandIn) Handler(what string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		from := netip.MustParseAddrPort(r.RemoteAddr).Addr().Unmap().WithZone("")
		s.mu.Lock()
		defer s.mu.Unlock()
		verdict := "served"
		switch what {
		case "ring0":
			if s.bound == nil {
				s.bound = map[string]netip.Addr{}
			}
			token := "tok-" + strconv.Itoa(len(s.bound)+1)
			s.bound[token] = from
			w.Header().Set("X-Genesis-Token", token)
			verdict = "issued " + token
		case "packet":
			token := r.Header.Get("X-Genesis-Token")
			if issued, ok := s.bound[token]; !ok || issued != from {
				s.seen = append(s.seen, Seen{what, from, "refused (402)"})
				http.Error(w, `{"error":"Genesis token not valid for this client"}`, http.StatusPaymentRequired)
				return
			}
			verdict = "accepted"
		}
		s.seen = append(s.seen, Seen{what, from, verdict})
		_, _ = w.Write(body)
	}
}

func (s *TokenStandIn) Seen() []Seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Seen(nil), s.seen...)
}
