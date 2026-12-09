package dashboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/quiesce"
	"github.com/aiii-dot-id/aii-os/internal/sections"
	"github.com/coder/websocket"
)

//go:embed static/*
var staticFS embed.FS

const shippedPrefix = "/shipped/"

const plainPrefix = "/plain/"

type Server struct {
	sectionKey []byte

	voiceControlsFailed atomic.Uint64

	voiceControlsUnheld atomic.Uint64

	wsMu    sync.Mutex
	wsConns map[carrier]*wsClient

	voiceNotices voiceNotices

	voiceForgotten func([]string)

	configMu sync.Mutex

	continuityMu sync.Mutex

	interactionSignal chan struct{}
	interactionDone   chan struct{}
	outboxSignal      chan struct{}
	pumpCancel        context.CancelFunc
	pumpDone          chan struct{}

	turnCtx       context.Context
	turnCtxCancel context.CancelFunc

	jobsMu       sync.Mutex
	jobsWG       sync.WaitGroup
	jobsStopping bool

	requests inFlight

	auth atomic.Pointer[accessPolicy]

	servingKey atomic.Pointer[[]byte]

	refusedPause func(time.Duration)

	refused refusalGate

	unsigned                 unsignedGate
	foreignHosts, badOrigins minuteLines

	serviceWorkers minuteLines

	keylessLines minuteLines

	carriedLines minuteLines

	mux     *http.ServeMux
	reaches map[string]reach

	tickets ticketStore

	strangerBodyWait time.Duration

	wsAdmitHook func()

	configSendHook func(reqID string)
	sweepEvery     time.Duration

	rangeCap int

	gate *quiesce.Gate

	sessionMu    sync.Mutex
	sessionConns int
	lastActivity time.Time
	sessionGrace time.Duration

	lastOperatorAct time.Time

	voiceMu   sync.Mutex
	voiceBusy bool

	genesisInFlight atomic.Bool

	port   int
	addr   string
	server *http.Server

	tlsDir      string
	tlsMaterial *TLSMaterial
	startedAt   time.Time
	handler     *WSHandler
	mu          sync.RWMutex

	draftMu sync.Mutex
	draft   *replyDraft

	loopbackAddr string
	loopServer   *http.Server

	carried            *carriedListener
	carriedServer      *http.Server
	carrying           atomic.Bool
	carriedIdleSeconds int

	channelSessions atomic.Int64

	channelAttempts atomic.Uint64

	lookupIP func(ctx context.Context, network, host string) ([]netip.Addr, error)

	accessCode        atomic.Pointer[accessCode]
	accessCodeSeconds atomic.Int64
	now               func() time.Time

	machineAddrs func() ([]net.Addr, error)

	accessCodeSpent       func()
	hostsMu               sync.RWMutex
	allowedHosts          map[string]bool
	host                  string
	boundAddr             string
	pendingAddr           string
	pendingErr            string
	wasPending            bool
	onNetBound            func(boundAddr string)
	netBoundFired         bool
	pendingClosing        bool
	pendingBroadcastHeld  bool
	pendingBroadcastDirty bool
	pendingCancel         context.CancelFunc
	pendingWG             sync.WaitGroup
	listenFn              func(network, address string) (net.Listener, error)
	listenCtxFn           func(ctx context.Context, network, address string) (net.Listener, error)
	bindRetryEvery        time.Duration
	tls                   bool
	anyHostPort           string
	webhook               func(w http.ResponseWriter, r *http.Request, pluginID, hookPath string)

	origin string

	publicName string
	publicCert func() *tls.Certificate

	secMu        sync.RWMutex
	secReg       *sections.Registry
	layoutSource func() []byte
	themeSource  func() []byte

	overlayDir string

	approvedScripts map[string]string

	buildStamp string

	overlayReported map[string]bool

	overlayEvents []OverlayEvent
}

func New(host string, port int, handler *WSHandler) *Server {

	if handler == nil {
		handler = &WSHandler{}
	}
	s := &Server{
		sectionKey:        newSectionKey(),
		handler:           handler,
		port:              port,
		wsConns:           make(map[carrier]*wsClient),
		outboxSignal:      make(chan struct{}, 1),
		interactionSignal: make(chan struct{}, 1), interactionDone: make(chan struct{}),
		pumpDone:     make(chan struct{}),
		sessionGrace: 90 * time.Second,
		sweepEvery:   60 * time.Second,
		startedAt:    time.Now(),
	}

	s.mux, s.reaches = http.NewServeMux(), map[string]reach{}
	for _, rt := range s.routes() {
		s.reaches[rt.pattern] = rt.asks
		s.mux.HandleFunc(rt.pattern, s.walled(rt.asks, rt.serve))
	}

	if host == "" {
		host = "127.0.0.1"
	}
	s.host = host
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", s.port))
	s.server = &http.Server{
		Addr:    addr,
		Handler: s.requests.track(s.boundStrangerBody(s.unsignedRate(s.hostGate(s.noServiceWorker(s.mux))))),

		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 16,
	}
	s.addr = addr

	return s
}

type route struct {
	pattern string
	asks    reach
	serve   http.HandlerFunc
}

func (s *Server) routes() []route {
	return []route{

		{"GET /", reachFrame, s.serveFrame},

		{"GET /sections/{id}/{path...}", reachSection, s.handleSectionFile},
		{"GET /built-in-sections/{id}/{path...}", reachFrame, s.handleBuiltInSectionFile},

		{"GET /p/{id}/{path...}", reachBrowser, s.handleProjectFile},

		{"GET /w", reachBrowser, s.handleWorldFile},

		{"POST /upload", reachPage, s.handleUpload},

		{"POST /restore/upload", reachPage, s.handleRestoreUpload},

		{"POST /speech/say", reachPage, s.handleSpeechSay},
		{"GET /speech/say/{id}", reachMinted, s.handleSpeechPlay},
		{"GET /speech/heard", reachPage, s.handleSpeechHeard},

		{"POST /backups/download", reachBrowser, s.handleSnapshotDownload},

		{"GET /overlay/replacements", reachPage, s.handleOverlayReplacements},
		{"POST /overlay/set-aside", reachPage, s.handleOverlaySetAside},

		{"GET /overlay/scripts", reachPage, s.handleOverlayScripts},
		{"GET /overlay/scripts/file", reachPage, s.handleOverlayScriptFile},
		{"POST /overlay/scripts/approve", reachPage, s.handleOverlayScriptApprove},

		{"GET /auth/token", reachDoor, s.handleAccessToken},
		{"POST /auth/token", reachDoor, s.handleAccessToken},

		{"GET /auth/link", reachDoor, s.handleAccessCodeLink},
		{"GET /auth/link.js", reachDoor, s.handleAccessCodeLinkJS},

		{"POST /auth/launcher", reachDoor, s.handleLauncherLink},
		{"POST /auth/rotate", reachPage, s.handleRotateAccessToken},
		{"POST /auth/require", reachPage, s.handleRequireAccessToken},

		{"POST /auth/ticket", reachPage, s.handleTicket},

		{"GET /interaction/detail", reachPage, s.serveInteractionDetail},
		{"GET /interaction/thinking", reachPage, s.serveInteractionThinking},
		{"GET /interaction/turn-spend", reachPage, s.serveReceiptSpend},

		{"GET /record", reachPage, s.serveRecord},
		{"GET /record/payload", reachPage, s.serveRecordPayload},

		{"GET /sent", reachPage, s.serveSent},
		{"GET /sent/body", reachPage, s.serveSentBody},
		{"GET /settings-in-force", reachPage, s.serveSettingsInForce},

		{"GET " + WorkExportRoute, reachPage, s.serveWorkExport},

		{"GET /ws", reachSocket, s.handleWS},

		{"GET " + install.ServingRoute, reachOutside, s.handleServing},
		{"GET /oauth/callback", reachOutside, s.handleOAuthCallback},

		{"POST /hooks/{plugin}/{path...}", reachHook, s.handleWebhook},
		{"GET /hooks/{plugin}/{path...}", reachHook, s.handleWebhook},
	}
}

func (s *Server) serveFrame(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path

	shippedOnly, plain := false, false
	for _, prefix := range []string{shippedPrefix, plainPrefix} {
		if p == prefix[:len(prefix)-1] {
			http.Redirect(w, r, prefix, http.StatusFound)
			return
		}
	}
	if rest, ok := strings.CutPrefix(p, shippedPrefix); ok {
		p, shippedOnly = "/"+rest, true
	} else if rest, ok := strings.CutPrefix(p, plainPrefix); ok {
		p, plain = "/"+rest, true
	}
	if p == "/" {
		p = "/index.html"
	}
	ctype, embedOnly := frameType(path.Ext(p))
	if ctype == "" {
		http.NotFound(w, r)
		return
	}
	shippedOnly = shippedOnly || embedOnly

	var data []byte
	ok, compressible := false, false
	w.Header().Add("Vary", "Cookie")
	if !plain && (!shippedOnly || path.Ext(p) == ".css") && tokenAuthorizedUnder(s.auth.Load(), r) {
		data, ok = s.overlayAsset(p)
	}
	if !ok {

		var err error
		data, err = staticFS.ReadFile("static" + p)
		if err != nil {
			if p == "/index.html" {

				http.Error(w, "cannot read index.html", http.StatusInternalServerError)
				return
			}
			http.NotFound(w, r)
			return
		}
		compressible = !compressed[ctype]
	}

	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Security-Policy", uiCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	referrerPolicy := "no-referrer"
	if p == "/index.html" {

		referrerPolicy = "same-origin"
	}
	w.Header().Set("Referrer-Policy", referrerPolicy)
	if p == "/section-api.js" || strings.HasPrefix(p, "/fonts/") {

		w.Header().Set("Access-Control-Allow-Origin", "*")
	}

	w.Header().Set("Cache-Control", "no-cache")

	if compressible {
		w.Header().Add("Vary", "Accept-Encoding")
		gz := gzipOf(p, data)
		useGzip, acceptable := negotiateGzip(r.Header.Values("Accept-Encoding"), gz != nil)
		if !acceptable {
			http.Error(w, "this file is sent only as itself or gzip, and the request accepts neither", http.StatusNotAcceptable)
			return
		}
		if useGzip {
			data = gz
			w.Header().Set("Content-Encoding", "gzip")
		}
	}

	sum := sha256.Sum256(data)
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)

	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.jobsMu.Lock()
	s.jobsStopping = true
	s.jobsMu.Unlock()
	s.hostsMu.Lock()
	s.pendingClosing = true
	pendingCancel := s.pendingCancel
	s.hostsMu.Unlock()
	if pendingCancel != nil {
		pendingCancel()
	}
	s.pendingWG.Wait()
	s.mu.RLock()
	pumpCancel, turnCancel := s.pumpCancel, s.turnCtxCancel
	s.mu.RUnlock()
	if pumpCancel != nil {
		pumpCancel()
	}

	if turnCancel != nil {
		turnCancel()
	}
	for _, c := range s.conns(nil) {

		c.CloseNow()
	}

	servers := []*http.Server{s.server}
	if s.loopServer != nil {
		servers = append(servers, s.loopServer)
	}
	if s.carriedServer != nil {
		s.carrying.Store(false)
		servers = append(servers, s.carriedServer)
	}
	drained := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { drained <- srv.Shutdown(ctx) }()
	}
	var shutdownErr error
	for range servers {

		shutdownErr = errors.Join(shutdownErr, <-drained)
	}

	settleErr := s.Settle(ctx)
	if shutdownErr == nil && settleErr == nil {
		return nil
	}
	if ctx.Err() == nil {
		return errors.Join(shutdownErr, settleErr)
	}

	for _, srv := range servers {
		_ = srv.Close()
	}
	return &DrainCut{Cause: ctx.Err()}
}

func (s *Server) noteOperatorAct() {
	s.sessionMu.Lock()
	s.lastOperatorAct = time.Now()
	s.sessionMu.Unlock()
}

func (s *Server) OperatorActiveWithin(d time.Duration) bool {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	return !s.lastOperatorAct.IsZero() && time.Since(s.lastOperatorAct) <= d
}

func isOperatorAct(msgType string) bool {
	switch msgType {
	case "query", "probe", "hello", "":
		return false
	}
	return true
}

func (s *Server) SessionLive() bool {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.sessionConns > 0 {
		return true
	}
	if s.sessionGrace > 0 && !s.lastActivity.IsZero() {
		return time.Since(s.lastActivity) < s.sessionGrace
	}
	return false
}

func (s *Server) PageOpen() bool {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	return len(s.wsConns) > 0
}

func (s *Server) forgetConn(conn carrier) bool {
	s.wsMu.Lock()
	_, present := s.wsConns[conn]
	delete(s.wsConns, conn)
	last := present && len(s.wsConns) == 0
	s.wsMu.Unlock()
	if h := s.currentHandler(); last && h != nil && h.PagesClosed != nil {
		h.PagesClosed()
	}
	return present
}

func (s *Server) conns(keep func(carrier, *wsClient) bool) []carrier {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	out := make([]carrier, 0, len(s.wsConns))
	for c, cl := range s.wsConns {
		if keep == nil || keep(c, cl) {
			out = append(out, c)
		}
	}
	return out
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	admitted := s.auth.Load()
	if !s.wsAuthorizedUnder(admitted, r) {

		if s.wsOriginAllowed(r) && s.guessed(r) {
			s.credentialRefused(r)
		} else if s.badOrigins.own(s.refusalLines(), func(n uint64) {
			logsink.Warn("dashboard.refusal", "%d more session(s) refused for their origin or sign-in in the last minute", n)
		}) {
			logsink.Warn("dashboard.refusal", "refused: origin %q host %q failed auth: %s", peerSaid(r.Header.Get("Origin"), refusalPeerTextBytes), peerSaid(r.Host, refusalPeerTextBytes), s.sessionLacks(admitted, r))
		}
		http.Error(w, "unauthorized", http.StatusForbidden)
		return
	}
	if h := s.currentHandler(); h.Interactions != nil && r.URL.Query().Get("interaction_version") != "1" {
		http.Error(w, "dashboard protocol changed; reload the page", http.StatusUpgradeRequired)
		return
	}
	socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{

		InsecureSkipVerify: true,
	})
	if err != nil {
		logsink.Warn("dashboard.error", "accept error: %v", err)
		return
	}
	defer socket.Close(websocket.StatusNormalClosure, "")

	socket.SetReadLimit(maxVoiceFrameBytes)

	ctx, cancelConn := context.WithCancel(r.Context())
	defer cancelConn()

	if !s.admitHello(ctx, socket, admitted, r) {
		return
	}

	conn, release, alive := s.chooseCarrier(ctx, socket, r, &s.channelSessions)
	if !alive {
		return
	}
	defer release()

	if s.wsAdmitHook != nil {
		s.wsAdmitHook()
	}

	s.jobsMu.Lock()
	if s.jobsStopping {
		s.jobsMu.Unlock()
		conn.CloseNow()
		return
	}
	s.wsMu.Lock()
	if cutsOff(admitted, s.auth.Load()) {
		s.wsMu.Unlock()
		s.jobsMu.Unlock()
		logsink.Info("dashboard.refusal", "refused: the access policy changed while the session was being admitted")
		conn.CloseNow()
		return
	}
	cl := &wsClient{interactionVersion: r.URL.Query().Get("interaction_version"), interactionRequests: make(chan ClientMessage, 1), addr: r.RemoteAddr, agent: r.UserAgent(), secretsOK: privateConnection(r), origin: requestScheme(r) + "://" + r.Host, policy: admitted}
	s.wsConns[conn] = cl
	s.wsMu.Unlock()
	s.jobsMu.Unlock()
	defer func() { s.connectionGone(conn, cl) }()

	s.sessionMu.Lock()
	s.sessionConns++
	s.sessionMu.Unlock()
	defer func() {
		s.sessionMu.Lock()
		s.sessionConns--
		s.sessionMu.Unlock()
	}()

	h := s.currentHandler()
	if h.Interactions != nil {
		s.sendMsg(ctx, conn, ServerMessage{Type: "interaction_changed"})
	}

	s.carryOutbox(ctx, h, []carrier{conn}, false, "")

	s.replayOwedVoiceNotices(conn)

	s.sendStatus(ctx, conn, h)

	if h.Interactions == nil && h.RecentTurns != nil {
		if turns, err := h.RecentTurns(); err == nil && len(turns) > 0 {
			s.sendMsg(ctx, conn, ServerMessage{Type: "history", History: turns})
		}
	}

	if h.TurnActive != nil && h.TurnActive() {
		s.sendMsg(ctx, conn, ServerMessage{Type: "response", Message: "", Stream: true})
	}
	if msg, ok := s.draftForConnect(); ok {
		s.sendMsg(ctx, conn, msg)
	}

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		s.sessionMu.Lock()
		s.lastActivity = time.Now()
		s.sessionMu.Unlock()

		if typ == websocket.MessageBinary {
			if len(data) > 0 && data[0] == voiceStreamVersion {
				s.handleVoiceStream(ctx, conn, data)
			} else {
				s.handleVoiceFrame(ctx, conn, data)
			}
			continue
		}

		if len(data) > maxTextFrameBytes {
			s.sendError(ctx, conn, "message too large")
			continue
		}

		var msg ClientMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			s.sendError(ctx, conn, "invalid message format")
			continue
		}

		var requestEnvelope map[string]json.RawMessage
		if err := json.Unmarshal(data, &requestEnvelope); err == nil {
			if raw, present := requestEnvelope["request_options"]; present || msg.RequestOptions != nil {
				if msg.Type != "chat" || string(raw) == "null" {
					s.sendRequestError(ctx, conn, msg.RequestID, "REQUEST_OPTIONS_INVALID", "request_options requires a chat request and an object")
					continue
				}
				if err := interaction.Strict(data, &msg); err != nil {
					s.sendRequestError(ctx, conn, msg.RequestID, "REQUEST_OPTIONS_INVALID", err.Error())
					continue
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(raw, &fields); err != nil {
					s.sendRequestError(ctx, conn, msg.RequestID, "REQUEST_OPTIONS_INVALID", "request_options must be an object")
					continue
				}
				nullOption := false
				for _, key := range []string{"allowed_tools", "response_format"} {
					if value, exists := fields[key]; exists && string(value) == "null" {
						nullOption = true
					}
				}
				if nullOption {
					s.sendRequestError(ctx, conn, msg.RequestID, "REQUEST_OPTIONS_INVALID", "omit an unused option; null cannot specify a request constraint")
					continue
				}
			}
		}
		if msg.Type == "query" && msg.Query == "interaction" {
			var envelope map[string]json.RawMessage
			if err := interaction.Strict(data, &envelope); err != nil {
				s.interactionError(ctx, conn, msg.RequestID, err)
				continue
			}
			var query interaction.Query
			if err := interaction.Strict(envelope["interaction_query"], &query); err != nil {
				s.interactionError(ctx, conn, msg.RequestID, err)
				continue
			}
			msg.InteractionQuery = &query
		}
		if isOperatorAct(msg.Type) {
			s.noteOperatorAct()
		}
		switch msg.Type {
		case "voice_session":
			s.handleVoiceSession(ctx, conn, msg.Voice)
			continue
		case "presence":

			continue
		case "hello":

			continue
		case "probe":
			s.wsProbe(ctx, conn, msg)
		case "chat":

			h := s.currentHandler()

			typed := interaction.WithSaid(WithAttachments(ctx, msg.Attachments), interaction.SaidTyped)
			s.runOperatorRequest(typed, conn, h, msg.Message, msg.RequestOptions, nil, msg.RequestID)

		case "ask":
			s.wsAsk(ctx, conn, msg)

		case "cancel":
			s.wsCancel(ctx, conn)

		case "query":
			h := s.currentHandler()
			switch msg.Query {
			case "status":
				if status, ok := s.statusMessage(h); ok {
					status.RequestID = msg.RequestID
					s.sendMsg(ctx, conn, status)
				}
			case "interaction":
				s.sendInteractionQuery(ctx, conn, h, msg)
			case "history":
				s.queryHistory(ctx, conn, h, msg)
			case "sections":

				s.sendMsg(ctx, conn, s.sectionsMessage())
			case "ui_layout":
				s.sendMsg(ctx, conn, s.layoutMessage())
			case "ui_theme":
				s.sendMsg(ctx, conn, s.themeMessage())
			case "ui.overlay":

				s.sendMsg(ctx, conn, s.overlayMessage())
			case "steering":

				s.sendMsg(ctx, conn, s.steeringMessage(h))
			case "outbox":
				s.sendOutbox(ctx, conn, h, msg.RequestID)
			case "held_mail":
				s.handleMailRepair(ctx, conn, h, msg)
			case "messages":
				s.handleMessages(ctx, conn, h, msg)
			case "projects":
				s.sendProjects(ctx, conn, h, msg.RequestID)
			case "workspace":
				s.sendWorkspace(ctx, conn, h, msg.Name, msg.RequestID)
			case "sandbox":
				s.sendSandbox(ctx, conn, h, msg.RequestID)
			case "work":
				s.queryWork(ctx, conn, h, msg.RequestID)
			case "tools":
				s.queryTools(ctx, conn, h, msg.RequestID)
			case "recall":
				s.queryRecall(ctx, conn, h, msg)
			case "belief_trail":
				s.queryBeliefTrail(ctx, conn, h, msg)
			case "identity":
				s.queryIdentity(ctx, conn, h, msg.RequestID)
			case "config":
				s.queryConfig(ctx, conn, h, msg.RequestID)
			case "asks":
				s.queryAsks(ctx, conn, h)
			case "providers":
				s.queryProviders(ctx, conn, h)
			case "discover":
				s.queryDiscover(ctx, conn, h, msg)
			case "speech_lists":
				s.querySpeechLists(ctx, conn, h, msg)
			case "continuity":
				s.queryContinuity(ctx, conn, h, msg.RequestID)
			case "logs":
				s.queryLogs(ctx, conn, h, msg)
			case "spend":
				s.querySpend(ctx, conn, h, msg)
			default:
				s.sendErrorFor(ctx, conn, msg.RequestID, "unknown query: "+msg.Query)
			}

		case "sandbox_add", "sandbox_remove":
			s.wsSandboxChange(ctx, conn, msg)

		case "sandbox_switch":
			s.wsSandboxSwitch(ctx, conn, msg)

		case "agent_notes_copy":
			s.wsAgentNotesCopy(ctx, conn, msg)

		case "project":
			s.wsProject(ctx, conn, msg)

		case "plugin":
			s.wsPlugin(ctx, conn, msg)

		case "restart":
			s.wsRestart(ctx, conn, msg)

		case "catalog_refresh":
			s.wsCatalogRefresh(ctx, conn, msg)

		case "config_set":
			s.wsConfigSet(ctx, conn, cl, msg)

		case "theme_set":
			s.wsThemeSet(ctx, conn, msg)

		case "pass_now":
			s.wsPassNow(ctx, conn, h, msg)

		case "tool_toggle":
			s.wsToolToggle(ctx, conn, msg)

		case "genesis":
			s.wsGenesis(ctx, conn, msg)

		case "public_name_claim", "public_name_retry", "public_name_move", "public_name_look", "public_name_state":
			s.wsPublicName(ctx, conn, msg)

		case "access_code", "access_code_cancel":
			s.wsAccessCode(ctx, conn, cl, msg)

		case "restore_new":
			s.answerRestoreNew(ctx, msg, cl.secretsOK,
				func(rep RestoreNewReply) {
					s.sendMsg(ctx, conn, ServerMessage{RequestID: msg.RequestID, Type: "restore_new", RestoreNew: &rep})
				},
				func(text string) { s.sendErrorFor(ctx, conn, msg.RequestID, text) })

		case "backups":
			s.handleBackups(ctx, conn, msg, cl.secretsOK)

		case "update_check":
			s.wsUpdateCheck(ctx, conn, msg)
		case "uninstall":
			s.wsUninstall(ctx, conn, msg)
		case "provider_signin_cancel", "profile_signin_cancel":
			s.wsSignInCancel(ctx, conn, msg)
		case "provider_signin":
			s.wsProviderSignIn(ctx, conn, msg)
		case "provider_signin_complete":
			s.wsProviderSignInComplete(ctx, conn, msg)
		case "repair_mail", "inspect_mail":
			s.handleMailRepair(ctx, conn, s.currentHandler(), msg)
		case "grade":
			s.wsGrade(ctx, conn, msg)

		case "profile_signin":
			s.wsProfileSignIn(ctx, conn, msg)
		case "profile_signin_complete", "profile_device", "profile_disconnect", "auth_profile_set", "auth_profile_delete":
			s.wsProfileAct(ctx, conn, msg)
		case "plugin_key_set", "plugin_key_clear":
			s.handlePluginKey(ctx, conn, s.currentHandler(), msg, cl.secretsOK)
			continue
		case "plugin_setting_choices":
			s.handleSettingChoices(ctx, conn, s.currentHandler(), msg)
			continue
		case "plugin_stored":
			s.handlePluginStored(ctx, conn, s.currentHandler(), msg, cl.secretsOK)
			continue
		case "effort_set":
			s.wsEffortSet(ctx, conn, msg)

		case "provider_set", "provider_delete", "provider_repair", "provider_remove_broken", "speech_service":
			s.wsProviderEdit(ctx, conn, msg)

		case "local_look":
			s.wsLocalLook(ctx, conn, msg)
		case "local_add":
			s.wsLocalAdd(ctx, conn, msg)

		default:

			s.sendErrorFor(ctx, conn, msg.RequestID, askedForWhatIsGone(msg.Type))
		}
	}
}

func askedForWhatIsGone(what string) string {
	return "This page and the running program are different versions, and the page asked for something the program does not do (" + what + "). Reload the page."
}

type wsClient struct {
	interactionVersion  string
	interactionRead     atomic.Bool
	interactionRequests chan ClientMessage
	mu                  sync.Mutex

	addr, agent string

	policy *accessPolicy

	secretsOK bool

	origin string

	vmu     sync.Mutex
	voice   *connVoice
	opening *voiceOpenAttempt

	opened []string

	viewing string
}

func (s *Server) signedIn(conn carrier) bool {
	cl, now := s.client(conn), s.auth.Load()
	return cl != nil && cl.policy != nil && now != nil &&
		now.required && now.hash != "" && cl.policy.required && cl.policy.hash == now.hash
}

func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h := s.currentHandler()
	q := r.URL.Query()
	if h == nil || h.OAuthCallback == nil || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["error"]) > 1 || (q.Get("code") == "" && q.Get("error") == "") {
		http.Error(w, "No matching sign-in. Return to AII OS and try again.", http.StatusBadRequest)
		return
	}
	if err := h.OAuthCallback(q.Get("code"), q.Get("state"), q.Get("error")); err != nil {
		http.Error(w, "Sign-in did not complete. Return to AII OS and try again.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, "<!doctype html><title>AII OS</title><p>Signed in. Return to your AII OS tab.</p>")
}
