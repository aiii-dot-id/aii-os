package dashboard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	DefaultBindRetrySeconds = 5

	MinBindRetrySeconds = 1
	MaxBindRetrySeconds = 300
)

func SchemeFor(tls bool) string {
	if tls {
		return "https"
	}
	return "http"
}

func (s *Server) Scheme() string { return SchemeFor(s.tls) }

func (s *Server) AdvertisedOrigin() string {
	s.hostsMu.RLock()
	defer s.hostsMu.RUnlock()
	return s.origin
}

func (s *Server) Origin() string {
	s.hostsMu.RLock()
	pending := s.pendingAddr
	origin := s.origin
	addr := s.boundAddr
	s.hostsMu.RUnlock()
	if pending != "" {
		return s.LocalURL()
	}
	if origin != "" {
		return origin
	}
	if addr == "" {
		addr = s.addr
	}

	if host, port, err := net.SplitHostPort(addr); err == nil && isWildcard(host) {
		addr = net.JoinHostPort("127.0.0.1", port)
	}
	return s.Scheme() + "://" + addr
}

func (s *Server) LocalURL() string {
	s.hostsMu.RLock()
	loopback := s.loopbackAddr
	bound := s.boundAddr
	s.hostsMu.RUnlock()
	if loopback != "" {
		return "http://" + loopback
	}
	host, port, err := net.SplitHostPort(bound)
	if err != nil {
		return ""
	}
	if isWildcard(host) {
		ip := net.ParseIP(host)
		if ip != nil && ip.To4() == nil {
			host = "::1"
		} else {
			host = "127.0.0.1"
		}
	}
	if IsLoopback(host) {
		return s.Scheme() + "://" + net.JoinHostPort(host, port)
	}
	return ""
}

func (s *Server) AddressURL() string {
	s.hostsMu.RLock()
	pending := s.pendingAddr
	bound := s.boundAddr
	s.hostsMu.RUnlock()
	if pending != "" {
		return ""
	}
	host, _, err := net.SplitHostPort(bound)
	if err != nil || IsLoopback(host) || isWildcard(host) {
		return ""
	}
	return s.Scheme() + "://" + bound
}

func (s *Server) SetBindRetryInterval(d time.Duration) {
	if d > 0 {
		s.bindRetryEvery = d
	}
}

func (s *Server) WasPendingBind() bool {
	s.hostsMu.RLock()
	defer s.hostsMu.RUnlock()
	return s.wasPending
}

func (s *Server) PendingBindAddr() string {
	s.hostsMu.RLock()
	defer s.hostsMu.RUnlock()
	return s.pendingAddr
}

func (s *Server) PendingBindError() string {
	s.hostsMu.RLock()
	defer s.hostsMu.RUnlock()
	return s.pendingErr
}

func (s *Server) OnNetworkBound(fn func(boundAddr string)) {
	if fn == nil {
		return
	}
	var fireAddr string
	s.hostsMu.Lock()
	s.onNetBound = fn
	if s.wasPending && s.pendingAddr == "" && s.boundAddr != "" && !s.netBoundFired && !s.pendingClosing {
		s.netBoundFired = true
		fireAddr = s.boundAddr
	}
	s.hostsMu.Unlock()
	if fireAddr != "" {
		fn(fireAddr)
	}
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func isWildcard(host string) bool {
	if host == "0.0.0.0" || host == "::" || host == "" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

func IsLoopback(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func (s *Server) TLSMaterial() *TLSMaterial { return s.tlsMaterial }

func (s *Server) SetOrigin(origin string) {
	s.hostsMu.Lock()
	defer s.hostsMu.Unlock()
	s.origin = strings.TrimSuffix(origin, "/")
}

func (s *Server) SetPublicCertificate(name string, source func() *tls.Certificate) {
	s.hostsMu.Lock()
	defer s.hostsMu.Unlock()
	s.publicName = strings.ToLower(name)
	s.publicCert = source
}

func (s *Server) getCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.hostsMu.RLock()
	name, source := s.publicName, s.publicCert
	s.hostsMu.RUnlock()
	if name == "" || source == nil || !strings.EqualFold(hello.ServerName, name) {
		return nil, nil
	}
	return source(), nil
}

func isConcreteNetworkBindHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" || IsLoopback(h) || isWildcard(h) {
		return false
	}
	return true
}

func listenDashboard(addr string, configuredPort int, listen func(string, string) (net.Listener, error)) (net.Listener, net.Listener, string, error) {
	const attempts = 16
	var collision error
	for attempt := 0; attempt < attempts; attempt++ {
		ln, err := listen("tcp", addr)
		if err != nil {
			if isAddrNotAvail(err) {
				cfgHost, cfgPort, splitErr := net.SplitHostPort(addr)
				if splitErr == nil && isConcreteNetworkBindHost(cfgHost) {
					loopback, lerr := listen("tcp", net.JoinHostPort("127.0.0.1", cfgPort))
					if lerr != nil {
						return nil, nil, "", fmt.Errorf("configured address %s is not available yet (%w), and loopback 127.0.0.1:%s could not be bound: %v", addr, err, cfgPort, lerr)
					}
					_, actualPort, perr := net.SplitHostPort(loopback.Addr().String())
					if perr != nil {
						loopback.Close()
						return nil, nil, "", perr
					}
					return nil, loopback, net.JoinHostPort(cfgHost, actualPort), nil
				}
			}
			return nil, nil, "", err
		}
		actualHost, actualPort, err := net.SplitHostPort(ln.Addr().String())
		if err != nil {
			ln.Close()
			return nil, nil, "", err
		}
		if IsLoopback(actualHost) || isWildcard(actualHost) {
			return ln, nil, "", nil
		}
		loopback, err := listen("tcp", "127.0.0.1:"+actualPort)
		if err == nil {
			return ln, loopback, "", nil
		}
		ln.Close()
		if configuredPort != 0 {
			return nil, nil, "", fmt.Errorf("the loopback companion 127.0.0.1:%s of the %s bind could not be bound: %w", actualPort, addr, err)
		}
		collision = err
	}
	return nil, nil, "", fmt.Errorf("could not reserve one ephemeral port for both network and loopback listeners: %w", collision)
}

func (s *Server) Start(tlsDir string) (string, error) {
	return s.StartWithListen(tlsDir, nil)
}

func (s *Server) StartWithListen(tlsDir string, listen func(string, string) (net.Listener, error)) (string, error) {
	s.tlsDir = tlsDir
	listenCtx := s.listenCtxFn
	if listenCtx == nil {
		if s.listenFn != nil {
			fn := s.listenFn
			listenCtx = func(_ context.Context, network, address string) (net.Listener, error) {
				return fn(network, address)
			}
		} else if listen != nil {
			fn := listen
			listenCtx = func(_ context.Context, network, address string) (net.Listener, error) {
				return fn(network, address)
			}
		} else {
			lc := &net.ListenConfig{}
			listenCtx = lc.Listen
		}
	}
	listen = func(network, address string) (net.Listener, error) {
		return listenCtx(context.Background(), network, address)
	}
	ln, pairedLoopback, pendingAddr, err := listenDashboard(s.addr, s.port, listen)
	if err != nil {
		return "", fmt.Errorf("listen failed: %w", err)
	}

	var actualAddr, actualHost, actualPort string
	if ln != nil {
		actualAddr = ln.Addr().String()
		s.hostsMu.Lock()
		s.boundAddr = actualAddr
		s.hostsMu.Unlock()

		ln = newLimitListener(ln, maxConcurrentConns)

		actualHost, actualPort, err = net.SplitHostPort(actualAddr)
		if err != nil {
			ln.Close()
			if pairedLoopback != nil {
				pairedLoopback.Close()
			}
			return "", fmt.Errorf("split listen addr %q: %w", actualAddr, err)
		}

		s.hostsMu.Lock()
		if s.allowedHosts == nil {
			s.allowedHosts = map[string]bool{}
		}
		s.allowedHosts[actualAddr] = true
		s.allowedHosts[net.JoinHostPort(s.host, actualPort)] = true
		if s.host == "127.0.0.1" || s.host == "::1" || s.host == "localhost" {
			s.allowedHosts["127.0.0.1:"+actualPort] = true
			s.allowedHosts["localhost:"+actualPort] = true
		}
		if isWildcard(actualHost) {
			s.anyHostPort = actualPort
		}
		s.hostsMu.Unlock()
		if isWildcard(actualHost) {
			logsink.Warn("dashboard.decision", "bound to %s — reachable from the whole network; the Host gate matches the port only", actualAddr)
		}
	} else {

		actualAddr = pairedLoopback.Addr().String()
		_, actualPort, err = net.SplitHostPort(actualAddr)
		if err != nil {
			pairedLoopback.Close()
			return "", fmt.Errorf("split loopback listen addr %q: %w", actualAddr, err)
		}
		actualHost = s.host
		s.hostsMu.Lock()
		if s.allowedHosts == nil {
			s.allowedHosts = map[string]bool{}
		}
		s.boundAddr = ""
		s.pendingAddr = pendingAddr
		s.wasPending = true
		s.hostsMu.Unlock()
	}

	var loopbacks []net.Listener
	if ln == nil || (!IsLoopback(actualHost) && !isWildcard(actualHost)) {
		for _, la := range []string{"127.0.0.1:" + actualPort, "[::1]:" + actualPort} {
			lln := pairedLoopback
			var lerr error
			if lln == nil || lln.Addr().String() != la {
				lln, lerr = listen("tcp", la)
			}
			if lerr != nil {
				logsink.Warn("dashboard.error", "loopback %s not served (%v)", la, lerr)
				continue
			}
			loopbacks = append(loopbacks, newLimitListener(lln, maxConcurrentConns))
			s.hostsMu.Lock()
			s.allowedHosts[la] = true
			if s.loopbackAddr == "" {
				s.loopbackAddr = la
				s.allowedHosts["localhost:"+actualPort] = true
			}
			s.hostsMu.Unlock()
		}
	}
	serveLoopbacks := func() {
		if len(loopbacks) == 0 {
			return
		}

		s.loopServer = &http.Server{
			Handler:           s.server.Handler,
			ReadHeaderTimeout: s.server.ReadHeaderTimeout,
			IdleTimeout:       s.server.IdleTimeout,
			MaxHeaderBytes:    s.server.MaxHeaderBytes,
		}
		for _, lln := range loopbacks {
			go func(l net.Listener) {
				if err := s.loopServer.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
					logsink.Error("dashboard.error", "dashboard loopback server error: %v", err)
				}
			}(lln)
		}
	}

	s.startCarried()

	if err := s.serveDashboardListener(ln, loopbacks, serveLoopbacks, actualAddr, actualHost, pendingAddr, listenCtx); err != nil {
		return "", err
	}
	return actualAddr, nil
}

func (s *Server) serveDashboardListener(ln net.Listener, loopbacks []net.Listener, serveLoopbacks func(), actualAddr, actualHost, pendingAddr string, listenCtx func(context.Context, string, string) (net.Listener, error)) error {

	if s.tlsDir == "" {
		s.tls = false
		if ln != nil && !IsLoopback(actualHost) {
			logsink.Warn("dashboard.decision", "serving PLAIN HTTP on %s — every word between this identity and its operator crosses the network in the clear, and the browser will refuse the microphone. Settings → Access → Serve over HTTPS.", actualAddr)
		} else if ln == nil {
			logsink.Warn("dashboard.decision", "configured address %s will serve PLAIN HTTP once bound — every word between this identity and its operator crosses the network in the clear, and the browser will refuse the microphone. Settings → Access → Serve over HTTPS.", pendingAddr)
		}
		s.startTurnLifecycles()
		serveLoopbacks()
		if ln != nil {
			go func() {
				if err := s.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					logsink.Error("dashboard.error", "dashboard server error: %v", err)
				}
			}()
		} else {
			s.startPendingBindWatcher(pendingAddr, listenCtx)
		}
		return nil
	}
	s.tls = true
	tlsHost := s.host
	if isWildcard(actualHost) {
		tlsHost = actualHost
	}
	mat, terr := ensureTLS(s.tlsDir, tlsHost)
	if terr != nil {
		if ln != nil {
			ln.Close()
		}
		for _, lln := range loopbacks {
			lln.Close()
		}
		return fmt.Errorf("dashboard TLS: %w", terr)
	}
	mat.BoundAddr = actualAddr

	s.tlsMaterial = mat
	if mat.Unnamed != "" {
		if mat.LegacyRootBlocksHost {
			logsink.Warn("dashboard.decision", "%s", LegacyRootReplaceNotice(mat.Unnamed, filepath.Dir(mat.CACertPath)))
		} else {
			logsink.Warn("dashboard.decision", "%s", UnnamedLine(mat.Unnamed))
		}
	}

	pair, perr := tls.LoadX509KeyPair(mat.LeafCert, mat.LeafKey)
	if perr != nil {
		if ln != nil {
			ln.Close()
		}
		for _, lln := range loopbacks {
			lln.Close()
		}
		return fmt.Errorf("dashboard TLS: certificate and key are not usable together (%s, %s): %w", mat.LeafCert, mat.LeafKey, perr)
	}

	s.server.TLSConfig = &tls.Config{Certificates: []tls.Certificate{pair}, GetCertificate: s.getCertificate}
	s.startTurnLifecycles()
	serveLoopbacks()
	if ln != nil {

		ln = newSniffListener(ln, s.bounceTarget)
		go func() {

			if err := s.server.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logsink.Error("dashboard.error", "dashboard server error: %v", err)
			}
		}()
	} else {
		s.startPendingBindWatcher(pendingAddr, listenCtx)
	}
	return nil
}

func (s *Server) startPendingBindWatcher(pendingAddr string, listenCtx func(context.Context, string, string) (net.Listener, error)) {
	every := s.bindRetryEvery
	if every <= 0 {
		every = DefaultBindRetrySeconds * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.hostsMu.Lock()
	if s.pendingClosing {
		s.hostsMu.Unlock()
		cancel()
		return
	}
	s.pendingCancel = cancel
	local := s.loopbackAddr
	s.hostsMu.Unlock()
	logsink.Info("dashboard.decision", "configured address %s is not available yet — serving on http://%s and retrying every %s", pendingAddr, local, every)
	s.pendingWG.Add(1)
	go func() {
		defer s.pendingWG.Done()
		s.watchPendingBind(ctx, pendingAddr, listenCtx, every)
	}()
}

func (s *Server) HoldPendingConfigBroadcast() {
	s.hostsMu.Lock()
	s.pendingBroadcastHeld = true
	s.hostsMu.Unlock()
}

func (s *Server) PendingConfigBroadcastHeld() bool {
	s.hostsMu.RLock()
	defer s.hostsMu.RUnlock()
	return s.pendingBroadcastHeld
}

func (s *Server) BroadcastPendingConfig() {
	s.broadcastPendingConfig()
}

func (s *Server) ReleasePendingConfigBroadcast(force bool) {
	s.hostsMu.Lock()
	s.pendingBroadcastHeld = false
	dirty := s.pendingBroadcastDirty
	s.pendingBroadcastDirty = false
	s.hostsMu.Unlock()
	if force || dirty {
		s.BroadcastConfig()
	}
}

func (s *Server) DiscardPendingConfigBroadcast() {
	s.hostsMu.Lock()
	s.pendingBroadcastHeld = true
	s.pendingBroadcastDirty = false
	s.hostsMu.Unlock()
}

func (s *Server) MarkPendingConfigDirtyForTest() {
	s.broadcastPendingConfig()
}

func (s *Server) broadcastPendingConfig() {
	s.hostsMu.Lock()
	if s.pendingBroadcastHeld {
		s.pendingBroadcastDirty = true
		s.hostsMu.Unlock()
		return
	}
	s.hostsMu.Unlock()
	s.BroadcastConfig()
}

func (s *Server) watchPendingBind(ctx context.Context, pendingAddr string, listenCtx func(context.Context, string, string) (net.Listener, error), every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	var lastErrLogged string
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		netLn, err := listenCtx(ctx, "tcp", pendingAddr)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if isAddrNotAvail(err) {
				if lastErrLogged != "" {
					lastErrLogged = ""
					s.hostsMu.Lock()
					cleared := s.pendingAddr != "" && s.pendingErr != ""
					if cleared {
						s.pendingErr = ""
					}
					s.hostsMu.Unlock()
					if cleared {
						logsink.Info("dashboard.decision", "configured address %s is not available on this machine yet; continuing to wait", pendingAddr)
						s.broadcastPendingConfig()
					}
				}
				continue
			}
			msg := err.Error()
			if msg != lastErrLogged {
				lastErrLogged = msg
				logsink.Warn("dashboard.error", "configured address %s could not be bound yet (%s); keeping loopback running and retrying", pendingAddr, msg)
				s.hostsMu.Lock()
				if s.pendingAddr != "" {
					s.pendingErr = msg
				}
				s.hostsMu.Unlock()
				s.broadcastPendingConfig()
			}
			continue
		}
		actualNetAddr := netLn.Addr().String()
		s.hostsMu.Lock()
		if s.pendingClosing {
			s.hostsMu.Unlock()
			netLn.Close()
			return
		}
		s.boundAddr = actualNetAddr
		s.pendingAddr = ""
		s.pendingErr = ""
		if s.allowedHosts == nil {
			s.allowedHosts = map[string]bool{}
		}
		s.allowedHosts[actualNetAddr] = true
		s.allowedHosts[pendingAddr] = true
		cb := s.onNetBound
		fireCB := cb != nil && !s.netBoundFired
		if fireCB {
			s.netBoundFired = true
		}
		useTLS := s.tls
		s.hostsMu.Unlock()

		netLn = newLimitListener(netLn, maxConcurrentConns)
		if useTLS {
			netLn = newSniffListener(netLn, s.bounceTarget)
			go func(l net.Listener) {
				if err := s.server.ServeTLS(l, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
					logsink.Error("dashboard.error", "dashboard server error: %v", err)
				}
			}(netLn)
		} else {
			go func(l net.Listener) {
				if err := s.server.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
					logsink.Error("dashboard.error", "dashboard server error: %v", err)
				}
			}(netLn)
		}
		logsink.Info("dashboard.decision", "configured address %s is now bound (%s)", actualNetAddr, SchemeFor(useTLS))
		s.broadcastPendingConfig()
		if fireCB {
			cb(actualNetAddr)
		}
		return
	}
}

func (s *Server) BindHost() string { return s.host }

func (s *Server) BoundPort() string {
	_, port, err := net.SplitHostPort(s.BoundAddr())
	if err != nil {
		return ""
	}
	return port
}

func (s *Server) BoundAddr() string {
	s.hostsMu.RLock()
	defer s.hostsMu.RUnlock()
	if s.boundAddr != "" {
		return s.boundAddr
	}
	return s.loopbackAddr
}

func (s *Server) bounceTarget(local net.Addr) string {
	if local != nil {
		return "https://" + local.String()
	}
	return "https://" + s.BoundAddr()
}
