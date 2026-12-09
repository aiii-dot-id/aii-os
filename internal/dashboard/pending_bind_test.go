package dashboard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type aliasListener struct {
	net.Listener
	addr net.Addr
}

func (a *aliasListener) Addr() net.Addr { return a.addr }

func TestPendingBindStartsOnLoopbackThenBindsNetworkAddress(t *testing.T) {
	for _, useTLS := range []bool{false, true} {
		name := "plain"
		if useTLS {
			name = "tls"
		}
		t.Run(name, func(t *testing.T) {
			const cfgHost = "192.0.2.10"
			var allowNet atomic.Bool
			var netDialAddrMu sync.Mutex
			var netDialAddr string

			s := New(cfgHost, 0, &WSHandler{})
			s.SetBindRetryInterval(15 * time.Millisecond)
			s.listenFn = func(network, address string) (net.Listener, error) {
				h, _, _ := net.SplitHostPort(address)
				if h == cfgHost {
					if !allowNet.Load() {
						return nil, wrapAddrNotAvail()
					}
					realLn, err := net.Listen(network, "127.0.0.1:0")
					if err != nil {
						return nil, err
					}
					netDialAddrMu.Lock()
					netDialAddr = realLn.Addr().String()
					netDialAddrMu.Unlock()
					_, p, _ := net.SplitHostPort(address)
					var portNum int
					_, _ = fmt.Sscanf(p, "%d", &portNum)
					return &aliasListener{
						Listener: realLn,
						addr:     &net.TCPAddr{IP: net.ParseIP(cfgHost), Port: portNum},
					}, nil
				}
				return net.Listen(network, address)
			}

			tlsDir := ""
			if useTLS {
				tlsDir = t.TempDir()
			}
			startedAddr, err := s.Start(tlsDir)
			if err != nil {
				t.Fatalf("Start with EADDRNOTAVAIL must fall back to loopback, got err: %v", err)
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := s.Shutdown(ctx); err != nil {
					t.Errorf("Shutdown: %v", err)
				}
			}()

			if !s.WasPendingBind() {
				t.Fatal("WasPendingBind must be true")
			}
			pending := s.PendingBindAddr()
			_, port, err := net.SplitHostPort(startedAddr)
			if err != nil {
				t.Fatalf("split startedAddr %q: %v", startedAddr, err)
			}
			wantPending := net.JoinHostPort(cfgHost, port)
			if pending != wantPending {
				t.Fatalf("PendingBindAddr = %q, want %q", pending, wantPending)
			}
			if got := s.AddressURL(); got != "" {
				t.Fatalf("AddressURL while pending = %q, want empty", got)
			}
			if got := s.LocalURL(); got != "http://127.0.0.1:"+port {
				t.Fatalf("LocalURL = %q, want http://127.0.0.1:%s", got, port)
			}
			if got := s.Origin(); got != s.LocalURL() {
				t.Fatalf("Origin while pending = %q, want LocalURL %q", got, s.LocalURL())
			}

			resp, err := http.Get(s.LocalURL() + "/")
			if err != nil {
				t.Fatalf("GET loopback while pending failed: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET loopback status = %d, want 200", resp.StatusCode)
			}

			boundCh := make(chan string, 1)
			s.OnNetworkBound(func(addr string) {
				boundCh <- addr
			})

			allowNet.Store(true)
			select {
			case got := <-boundCh:
				if got != wantPending {
					t.Fatalf("OnNetworkBound got %q, want %q", got, wantPending)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for pending network address to bind")
			}

			if got := s.PendingBindAddr(); got != "" {
				t.Fatalf("PendingBindAddr after bind = %q, want empty", got)
			}
			wantScheme := SchemeFor(useTLS)
			if got := s.AddressURL(); got != wantScheme+"://"+wantPending {
				t.Fatalf("AddressURL after bind = %q, want %q", got, wantScheme+"://"+wantPending)
			}

			netDialAddrMu.Lock()
			dialTarget := netDialAddr
			netDialAddrMu.Unlock()
			client := &http.Client{
				Timeout: 5 * time.Second,
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
				},
			}
			req, err := http.NewRequest("GET", wantScheme+"://"+dialTarget+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = wantPending
			nresp, err := client.Do(req)
			if err != nil {
				t.Fatalf("request to newly bound network listener failed: %v", err)
			}
			nresp.Body.Close()
			if nresp.StatusCode != http.StatusOK {
				t.Fatalf("newly bound network listener status = %d, want 200", nresp.StatusCode)
			}
		})
	}
}

func TestPendingBindImmediateRetryBeforeOnNetworkBoundStillDeliversOnce(t *testing.T) {
	const cfgHost = "192.0.2.11"
	var calls atomic.Int32

	s := New(cfgHost, 0, &WSHandler{})
	s.SetBindRetryInterval(5 * time.Millisecond)
	s.listenFn = func(network, address string) (net.Listener, error) {
		h, _, _ := net.SplitHostPort(address)
		if h == cfgHost {
			if calls.Add(1) == 1 {
				return nil, wrapAddrNotAvail()
			}
			realLn, err := net.Listen(network, "127.0.0.1:0")
			if err != nil {
				return nil, err
			}
			_, p, _ := net.SplitHostPort(address)
			var portNum int
			_, _ = fmt.Sscanf(p, "%d", &portNum)
			return &aliasListener{
				Listener: realLn,
				addr:     &net.TCPAddr{IP: net.ParseIP(cfgHost), Port: portNum},
			}, nil
		}
		return net.Listen(network, address)
	}

	startedAddr, err := s.Start("")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	}()
	_, port, _ := net.SplitHostPort(startedAddr)
	wantBound := net.JoinHostPort(cfgHost, port)

	deadline := time.Now().Add(5 * time.Second)
	for s.PendingBindAddr() != "" {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for immediate retry bind before OnNetworkBound")
		}
		time.Sleep(5 * time.Millisecond)
	}

	var fired atomic.Int32
	var gotAddr string
	s.OnNetworkBound(func(addr string) {
		fired.Add(1)
		gotAddr = addr
	})
	if fired.Load() != 1 || gotAddr != wantBound {
		t.Fatalf("OnNetworkBound after early bind: fired=%d addr=%q, want 1 and %q", fired.Load(), gotAddr, wantBound)
	}
}

func TestPendingBindScopingAndNonAddrNotAvailErrors(t *testing.T) {
	t.Run("eaddrinuse_at_start_stays_fatal", func(t *testing.T) {
		s := New("192.0.2.12", 0, &WSHandler{})
		s.listenFn = func(network, address string) (net.Listener, error) {
			return nil, wrapAddrInUse()
		}
		if _, err := s.Start(""); err == nil || !isAddrInUseErr(err) {
			t.Fatalf("Start with EADDRINUSE must fail fatally, got err=%v", err)
		}
	})

	t.Run("explicit_loopback_or_wildcard_eaddrnotavail_stays_fatal", func(t *testing.T) {
		for _, host := range []string{"::1", "127.0.0.1", "localhost", "::", "0.0.0.0"} {
			t.Run(host, func(t *testing.T) {
				var attempted []string
				_, _, pending, err := listenDashboard(net.JoinHostPort(host, "0"), 0, func(network, address string) (net.Listener, error) {
					attempted = append(attempted, address)
					return nil, wrapAddrNotAvail()
				})
				if err == nil || !isAddrNotAvail(err) {
					t.Fatalf("host %q with EADDRNOTAVAIL must stay fatal, got pending=%q err=%v", host, pending, err)
				}
				if pending != "" {
					t.Fatalf("host %q must not enter pending fallback, got pending=%q", host, pending)
				}
				if len(attempted) != 1 {
					t.Fatalf("host %q must not fall back to another bind address, attempted=%v", host, attempted)
				}
			})
		}
	})

	t.Run("retry_eaddrinuse_records_error_then_recovers", func(t *testing.T) {
		const cfgHost = "192.0.2.13"
		var phase atomic.Int32
		s := New(cfgHost, 0, &WSHandler{})
		s.SetBindRetryInterval(10 * time.Millisecond)
		s.listenFn = func(network, address string) (net.Listener, error) {
			h, _, _ := net.SplitHostPort(address)
			if h == cfgHost {
				switch phase.Load() {
				case 0:
					return nil, wrapAddrNotAvail()
				case 1:
					return nil, wrapAddrInUse()
				default:
					realLn, err := net.Listen(network, "127.0.0.1:0")
					if err != nil {
						return nil, err
					}
					_, p, _ := net.SplitHostPort(address)
					var portNum int
					_, _ = fmt.Sscanf(p, "%d", &portNum)
					return &aliasListener{
						Listener: realLn,
						addr:     &net.TCPAddr{IP: net.ParseIP(cfgHost), Port: portNum},
					}, nil
				}
			}
			return net.Listen(network, address)
		}

		if _, err := s.Start(""); err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = s.Shutdown(ctx)
		}()

		phase.Store(1)
		deadline := time.Now().Add(5 * time.Second)
		for s.PendingBindError() == "" {
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for PendingBindError on EADDRINUSE retry")
			}
			time.Sleep(10 * time.Millisecond)
		}
		wantErrMsg := wrapAddrInUse().Error()
		if !strings.Contains(s.PendingBindError(), wantErrMsg) {
			t.Fatalf("PendingBindError = %q, want substring %q", s.PendingBindError(), wantErrMsg)
		}

		resp, err := http.Get(s.LocalURL() + "/")
		if err != nil {
			t.Fatalf("loopback died during retry error: %v", err)
		}
		resp.Body.Close()

		phase.Store(2)
		deadline = time.Now().Add(5 * time.Second)
		for s.PendingBindAddr() != "" {
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for recovery bind")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := s.PendingBindError(); got != "" {
			t.Fatalf("PendingBindError must clear after bind, got %q", got)
		}
	})
}

func TestListenDashboardPreservesWildcardAndLoopbackAliases(t *testing.T) {
	cases := []struct {
		host          string
		shorthandBind string
	}{
		{host: "0", shorthandBind: "0.0.0.0"},
		{host: "0.0", shorthandBind: "0.0.0.0"},
		{host: "::"},
		{host: "127.1", shorthandBind: "127.0.0.1"},
		{host: "localhost"},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			netLn, loopLn, pending, err := listenDashboard(net.JoinHostPort(tc.host, "0"), 0, net.Listen)
			if err != nil {

				if tc.host == "::" && isAddrNotAvail(err) {
					t.Skip("IPv6 wildcard unavailable on this host")
				}

				var dnsErr *net.DNSError
				if tc.shorthandBind != "" && errors.As(err, &dnsErr) {
					if netLn != nil || loopLn != nil || pending != "" {
						t.Fatalf("DNS refusal for %q returned netLn=%v loopLn=%v pending=%q", tc.host, netLn, loopLn, pending)
					}
					netLn, loopLn, pending, err = listenDashboard(net.JoinHostPort(tc.host, "0"), 0, func(network, address string) (net.Listener, error) {
						h, p, splitErr := net.SplitHostPort(address)
						if splitErr == nil && h == tc.host {
							return net.Listen(network, net.JoinHostPort(tc.shorthandBind, p))
						}
						return net.Listen(network, address)
					})
					if err != nil {
						t.Fatalf("listenDashboard(%q -> %s): %v", tc.host, tc.shorthandBind, err)
					}
				} else {
					t.Fatalf("listenDashboard(%q): %v", tc.host, err)
				}
			}
			defer netLn.Close()
			if loopLn != nil {
				loopLn.Close()
				t.Fatalf("alias %q must bind a single listener with no paired loopback", tc.host)
			}
			if pending != "" {
				t.Fatalf("alias %q must not report pending=%q", tc.host, pending)
			}
		})
	}
}

func TestPendingBindRealKernelEAddrNotAvailAndCleanShutdown(t *testing.T) {

	s := New("192.0.2.10", 0, &WSHandler{})
	s.SetBindRetryInterval(20 * time.Millisecond)
	if _, err := s.Start(""); err != nil {
		t.Fatalf("Start with unassigned 192.0.2.10 failed: %v", err)
	}
	if s.PendingBindAddr() == "" {
		t.Fatal("expected PendingBindAddr to be set for unassigned 192.0.2.10")
	}
	resp, err := http.Get(s.LocalURL() + "/")
	if err != nil {
		t.Fatalf("GET loopback failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET loopback status = %d, want 200", resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown while pending: %v", err)
	}
}

func TestPendingBindBroadcastsConfigFrameImmediatelyOnSuccessWithoutCallback(t *testing.T) {
	var allow atomic.Bool
	const cfgHost = "192.0.2.15"

	var srv *Server
	h := &WSHandler{
		GetConfig: func() *ConfigState {
			return &ConfigState{
				Dashboard: DashboardState{
					Host:         cfgHost,
					Port:         0,
					PendingAddr:  srv.PendingBindAddr(),
					PendingError: srv.PendingBindError(),
				},
			}
		},
	}
	srv = New(cfgHost, 0, h)
	srv.SetBindRetryInterval(15 * time.Millisecond)
	srv.listenCtxFn = func(ctx context.Context, network, address string) (net.Listener, error) {
		host, port, _ := net.SplitHostPort(address)
		if host == cfgHost {
			if !allow.Load() {
				return nil, wrapAddrNotAvail()
			}
			realLn, err := net.Listen(network, "127.0.0.1:0")
			if err != nil {
				return nil, err
			}
			var portNum int
			_, _ = fmt.Sscanf(port, "%d", &portNum)
			return &aliasListener{
				Listener: realLn,
				addr:     &net.TCPAddr{IP: net.ParseIP(cfgHost), Port: portNum},
			}, nil
		}
		return (&net.ListenConfig{}).Listen(ctx, network, address)
	}

	if _, err := srv.Start(""); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	loopHost := strings.TrimPrefix(srv.LocalURL(), "http://")
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	conn, _, err := websocket.Dial(dctx, "ws://"+loopHost+"/ws?interaction_version=1", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"http://" + loopHost}},
	})
	if err != nil {
		t.Fatalf("ws dial loopback: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	waitForConns(t, srv, 1)

	if err := wsjson.Write(dctx, conn, ClientMessage{Type: "query", Query: "config"}); err != nil {
		t.Fatalf("write query config: %v", err)
	}
	readConfig := func(timeout time.Duration) *ConfigState {
		t.Helper()
		rctx, rcancel := context.WithTimeout(context.Background(), timeout)
		defer rcancel()
		for {
			var msg ServerMessage
			if err := wsjson.Read(rctx, conn, &msg); err != nil {
				t.Fatalf("read ws message waiting for config: %v", err)
			}
			if msg.Type == "config" && msg.Config != nil {
				return msg.Config
			}
		}
	}
	initial := readConfig(5 * time.Second)
	if initial.Dashboard.PendingAddr == "" {
		t.Fatalf("initial config frame missing PendingAddr: %+v", initial.Dashboard)
	}

	allow.Store(true)
	cleared := readConfig(5 * time.Second)
	if cleared.Dashboard.PendingAddr != "" || cleared.Dashboard.PendingError != "" {
		t.Fatalf("pushed config frame after bind did not clear pending state: %+v", cleared.Dashboard)
	}
}

func TestPendingBindShutdownCancelsInFlightRetryListen(t *testing.T) {
	const cfgHost = "192.0.2.16"
	inRetry := make(chan struct{})
	retryCancelled := make(chan struct{})
	var retryOnce sync.Once

	s := New(cfgHost, 0, &WSHandler{})
	s.SetBindRetryInterval(10 * time.Millisecond)
	var calls atomic.Int32
	s.listenCtxFn = func(ctx context.Context, network, address string) (net.Listener, error) {
		host, _, _ := net.SplitHostPort(address)
		if host == cfgHost {
			if calls.Add(1) == 1 {
				return nil, wrapAddrNotAvail()
			}
			retryOnce.Do(func() { close(inRetry) })
			<-ctx.Done()
			close(retryCancelled)
			return nil, ctx.Err()
		}
		return (&net.ListenConfig{}).Listen(ctx, network, address)
	}

	if _, err := s.Start(""); err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-inRetry:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for retry listen to enter in-flight state")
	}

	shutdownStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-retryCancelled:
	default:
		t.Fatal("Shutdown returned without cancelling in-flight retry listen context")
	}
	if elapsed := time.Since(shutdownStart); elapsed > time.Second {
		t.Fatalf("Shutdown took %v to cancel in-flight retry listen", elapsed)
	}
}

func TestPendingBindClearsStaleErrorWhenAddressDisappearsAgain(t *testing.T) {
	const cfgHost = "192.0.2.17"
	stage := make(chan int, 8)
	var srv *Server
	h := &WSHandler{
		GetConfig: func() *ConfigState {
			return &ConfigState{
				Dashboard: DashboardState{
					Host:         cfgHost,
					PendingAddr:  srv.PendingBindAddr(),
					PendingError: srv.PendingBindError(),
				},
			}
		},
	}
	srv = New(cfgHost, 0, h)
	srv.SetBindRetryInterval(10 * time.Millisecond)

	var first atomic.Bool
	srv.listenCtxFn = func(ctx context.Context, network, address string) (net.Listener, error) {
		host, port, _ := net.SplitHostPort(address)
		if host != cfgHost {
			return (&net.ListenConfig{}).Listen(ctx, network, address)
		}
		if first.CompareAndSwap(false, true) {
			return nil, wrapAddrNotAvail()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case s := <-stage:
			switch s {
			case 1:
				return nil, wrapAddrInUse()
			case 2:
				return nil, wrapAddrNotAvail()
			case 3:
				realLn, err := net.Listen(network, "127.0.0.1:0")
				if err != nil {
					return nil, err
				}
				var portNum int
				_, _ = fmt.Sscanf(port, "%d", &portNum)
				return &aliasListener{
					Listener: realLn,
					addr:     &net.TCPAddr{IP: net.ParseIP(cfgHost), Port: portNum},
				}, nil
			default:
				return nil, wrapAddrNotAvail()
			}
		}
	}

	if _, err := srv.Start(""); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	loopHost := strings.TrimPrefix(srv.LocalURL(), "http://")
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	conn, _, err := websocket.Dial(dctx, "ws://"+loopHost+"/ws?interaction_version=1", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"http://" + loopHost}},
	})
	if err != nil {
		t.Fatalf("ws dial loopback: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	waitForConns(t, srv, 1)

	readConfig := func() *ConfigState {
		t.Helper()
		rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer rcancel()
		for {
			var msg ServerMessage
			if err := wsjson.Read(rctx, conn, &msg); err != nil {
				t.Fatalf("read ws config frame: %v", err)
			}
			if msg.Type == "config" && msg.Config != nil {
				return msg.Config
			}
		}
	}

	wantInUse := wrapAddrInUse().Error()

	stage <- 1
	c1 := readConfig()
	if c1.Dashboard.PendingAddr == "" || c1.Dashboard.PendingError != wantInUse {
		t.Fatalf("after EADDRINUSE: got %+v, want PendingAddr!=empty and PendingError=%q", c1.Dashboard, wantInUse)
	}

	stage <- 2
	c2 := readConfig()
	if c2.Dashboard.PendingAddr == "" || c2.Dashboard.PendingError != "" {
		t.Fatalf("after returning to EADDRNOTAVAIL: got %+v, want PendingAddr!=empty and cleared PendingError", c2.Dashboard)
	}
	if got := srv.PendingBindError(); got != "" {
		t.Fatalf("PendingBindError() after returning to EADDRNOTAVAIL = %q, want empty", got)
	}

	stage <- 1
	c3 := readConfig()
	if c3.Dashboard.PendingAddr == "" || c3.Dashboard.PendingError != wantInUse {
		t.Fatalf("after second EADDRINUSE: got %+v, want PendingError=%q", c3.Dashboard, wantInUse)
	}

	stage <- 3
	c4 := readConfig()
	if c4.Dashboard.PendingAddr != "" || c4.Dashboard.PendingError != "" {
		t.Fatalf("after bind recovery: got %+v, want cleared pending state", c4.Dashboard)
	}
}

func TestPendingBindHoldPreventsPrematureBroadcastUntilRelease(t *testing.T) {
	for _, releaseMode := range []string{"release", "discard"} {
		t.Run(releaseMode, func(t *testing.T) {
			const cfgHost = "192.0.2.18"
			var configCalls atomic.Int32
			var srv *Server
			h := &WSHandler{
				GetConfig: func() *ConfigState {
					configCalls.Add(1)
					return &ConfigState{
						Dashboard: DashboardState{
							Host:         cfgHost,
							PendingAddr:  srv.PendingBindAddr(),
							PendingError: srv.PendingBindError(),
						},
					}
				},
			}
			srv = New(cfgHost, 0, h)
			srv.HoldPendingConfigBroadcast()
			srv.SetBindRetryInterval(10 * time.Millisecond)

			onBoundDone := make(chan struct{})
			srv.OnNetworkBound(func(string) { close(onBoundDone) })

			var calls atomic.Int32
			srv.listenCtxFn = func(ctx context.Context, network, address string) (net.Listener, error) {
				host, port, _ := net.SplitHostPort(address)
				if host != cfgHost {
					return (&net.ListenConfig{}).Listen(ctx, network, address)
				}
				switch calls.Add(1) {
				case 1:
					return nil, wrapAddrNotAvail()
				case 2:
					return nil, wrapAddrInUse()
				default:
					realLn, err := net.Listen(network, "127.0.0.1:0")
					if err != nil {
						return nil, err
					}
					var portNum int
					_, _ = fmt.Sscanf(port, "%d", &portNum)
					return &aliasListener{
						Listener: realLn,
						addr:     &net.TCPAddr{IP: net.ParseIP(cfgHost), Port: portNum},
					}, nil
				}
			}

			if _, err := srv.Start(""); err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(ctx)
			}()

			select {
			case <-onBoundDone:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for watchPendingBind to finish bind notification")
			}
			if srv.PendingBindAddr() != "" {
				t.Fatalf("PendingBindAddr still set after early bind: %q", srv.PendingBindAddr())
			}
			if got := configCalls.Load(); got != 0 {
				t.Fatalf("GetConfig was called %d times while pending broadcast was held, want 0", got)
			}

			if releaseMode == "release" {
				srv.ReleasePendingConfigBroadcast(false)
				if got := configCalls.Load(); got != 1 {
					t.Fatalf("ReleasePendingConfigBroadcast(false) called GetConfig %d times, want 1", got)
				}
			} else {
				srv.DiscardPendingConfigBroadcast()
				if got := configCalls.Load(); got != 0 {
					t.Fatalf("DiscardPendingConfigBroadcast() called GetConfig %d times, want 0", got)
				}

				srv.MarkPendingConfigDirtyForTest()
				if got := configCalls.Load(); got != 0 {
					t.Fatalf("post-Discard notification while held called GetConfig %d times, want 0", got)
				}
				srv.ReleasePendingConfigBroadcast(false)
				if got := configCalls.Load(); got != 1 {
					t.Fatalf("ReleasePendingConfigBroadcast(false) after post-Discard transition called GetConfig %d times, want 1", got)
				}
			}
		})
	}
}
