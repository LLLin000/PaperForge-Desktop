package companion

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	asterlink "github.com/LLLin000/AsterLink"
	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
)

const maxRequestBodyBytes = 2 << 20 // 2 MiB hard cap

// Backend decouples the Companion dual-transport server (AsterLink native UDS +
// optional HTTP/SSE 3rd-party bridge) from UI windows and Rust engines.
type Backend interface {
	WorkArea() Bounds
	SuggestCitations(ctx context.Context, query string, limit int, mode string) ([]engine.CiteSuggestion, string, error)
	GetPaperCard(ctx context.Context, citeKey string) (*engine.PaperCard, error)
	OnSummon(req SummonRequest, dock DockSnapshot)
	OnAnchor(req AnchorRequest, dock DockSnapshot)
	OnHide(dock DockSnapshot)
	OnExpand(req ExpandRequest)
	BasketSnapshot() (projectHint string, citeKeys []string)
}

// ThemeSyncHandler is an optional Backend extension invoked when a native peer
// (e.g. AsterLab) switches theme or text scale over AsterLink (`host.theme`).
type ThemeSyncHandler interface {
	OnThemeSync(ev asterlink.ThemeSyncEvent)
}

// HostContextHandler is an optional Backend extension invoked when a native peer
// streams cursor/project context (`host.context`) to prewarm paper cards & basket.
type HostContextHandler interface {
	OnHostContext(ev asterlink.HostContextEvent)
}

// PeerPresenceHandler is an optional Backend extension notified when a native
// AsterLink peer connects or disconnects, driving live host badge indicators.
type PeerPresenceHandler interface {
	OnPeerConnected(app, windowID string)
	OnPeerDisconnected(app, windowID string)
}

// ServerOptions configures the PaperForge Companion dual-transport server:
//   - Primary native transport: AsterLink v1 binary-framed full-duplex Unix Domain Socket
//   - Secondary compatibility bridge: loopback HTTP/SSE (127.0.0.1:18741) for 3rd-party hosts
type ServerOptions struct {
	SocketPath    string // native AsterLink UDS path (empty = disabled unless DefaultSocketPath passed)
	ListenAddr    string // HTTP bridge address (defaults to DefaultHTTPAddr; set "disabled" to run UDS-only)
	HandshakePath string // empty disables writing companion.json
	AppVersion    string
	MCPHTTPAddr   string
	Token         string // optional; auto-generated 256-bit token if empty
	Backend       Backend
}

// Server hosts both the native AsterLink v1 UDS bus and the loopback HTTP/SSE compatibility bridge.
type Server struct {
	opts     ServerOptions
	token    string
	native   *asterlink.Server
	listener net.Listener
	httpSrv  *http.Server
	addr     string

	mu             sync.Mutex
	dock           *DockController
	activeTab      TabID
	activeCiteKey  string
	activeCallback *InsertCallback

	sseMu   sync.Mutex
	sseSeq  atomic.Uint64
	clients map[chan SSEEvent]struct{}
}

// StartServer starts the native AsterLink v1 UDS server (when SocketPath != "") and/or
// the loopback HTTP/SSE compatibility bridge, then atomically writes companion.json.
func StartServer(opts ServerOptions) (*Server, error) {
	if opts.Backend == nil {
		return nil, errors.New("companion server requires non-nil Backend")
	}
	tok := strings.TrimSpace(opts.Token)
	if tok == "" {
		var err error
		tok, err = GenerateBootToken()
		if err != nil {
			return nil, err
		}
	}

	srv := &Server{
		opts:      opts,
		token:     tok,
		dock:      NewDockController(DefaultFloatWidth, DefaultFloatHeight),
		activeTab: TabSearch,
		clients:   make(map[chan SSEEvent]struct{}),
	}

	// 1. Primary native transport: AsterLink v1 over 0600 Unix Domain Socket.
	if sock := strings.TrimSpace(opts.SocketPath); sock != "" {
		nativeSrv, err := asterlink.Listen(asterlink.ServerOptions{
			SocketPath:    sock,
			Token:         tok,
			ServerApp:     "paperforge-desktop",
			ServerVersion: opts.AppVersion,
			Capabilities:  append([]string(nil), DefaultCapabilities...),
			InitialState:  srv.snapshotStateMap,
			OnConnect:     srv.handleNativeConnect,
			OnDisconnect:  srv.handleNativeDisconnect,
		})
		if err != nil {
			return nil, err
		}
		srv.native = nativeSrv
		srv.registerNativeHandlers(nativeSrv)
	}

	// 2. Secondary compatibility bridge: loopback HTTP/SSE for 3rd-party hosts.
	listenAddr := strings.TrimSpace(opts.ListenAddr)
	if listenAddr == "" {
		listenAddr = DefaultHTTPAddr
	}
	if !strings.EqualFold(listenAddr, "disabled") {
		if err := ensureLoopbackBindAddr(listenAddr); err != nil {
			if srv.native != nil {
				_ = srv.native.Close()
			}
			return nil, err
		}
		ln, err := net.Listen("tcp", listenAddr)
		if err != nil && listenAddr == DefaultHTTPAddr {
			ln, err = net.Listen("tcp", "127.0.0.1:0")
		}
		if err != nil {
			if srv.native != nil {
				_ = srv.native.Close()
			}
			return nil, fmt.Errorf("bind companion loopback server: %w", err)
		}
		srv.listener = ln
		srv.addr = ln.Addr().String()

		mux := http.NewServeMux()
		mux.HandleFunc("GET /v1/health", srv.handleHealth)
		mux.HandleFunc("POST /v1/float/summon", srv.handleSummon)
		mux.HandleFunc("POST /v1/float/anchor", srv.handleAnchor)
		mux.HandleFunc("POST /v1/float/hide", srv.handleHide)
		mux.HandleFunc("POST /v1/float/expand", srv.handleExpand)
		mux.HandleFunc("GET /v1/cite/suggest", srv.handleCiteSuggest)
		mux.HandleFunc("GET /v1/papers/{cite_key}/card", srv.handlePaperCard)
		mux.HandleFunc("GET /v1/events", srv.handleEvents)
		srv.registerNativeHTTPRoutes(mux)

		srv.httpSrv = &http.Server{
			Handler:           srv.securityMiddleware(mux),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			_ = srv.httpSrv.Serve(ln)
		}()
	}

	if opts.HandshakePath != "" {
		if err := WriteHandshakeAtomically(opts.HandshakePath, srv.Handshake()); err != nil {
			_ = srv.Close(context.Background())
			return nil, err
		}
	}
	return srv, nil
}

// Addr returns the bound HTTP bridge host:port (empty if HTTP bridge is disabled).
func (s *Server) Addr() string { return s.addr }

// SocketPath returns the bound native AsterLink v1 UDS path (empty if native UDS disabled).
func (s *Server) SocketPath() string {
	if s.native == nil {
		return ""
	}
	return s.native.SocketPath()
}

// Token returns the active per-boot Bearer/session token.
func (s *Server) Token() string { return s.token }

// ActiveNativePeer returns the live AsterLink session for the currently docked host
// (or any connected native peer fallback) for Tier-0 direct `host.insert` delivery.
func (s *Server) ActiveNativePeer() *asterlink.Session {
	if s.native == nil {
		return nil
	}
	s.mu.Lock()
	snap := s.dock.Snapshot()
	s.mu.Unlock()
	if p := s.native.PeerByWindow(snap.DockedWindowID, snap.DockedApp); p != nil {
		return p
	}
	peers := s.native.Peers()
	if len(peers) > 0 {
		return peers[0]
	}
	return nil
}

// Handshake returns the CompanionHandshake describing both native IPC and HTTP bridge endpoints.
func (s *Server) Handshake() CompanionHandshake {
	hs := CompanionHandshake{
		ProtocolVersion: ProtocolVersion,
		AppVersion:      s.opts.AppVersion,
		PID:             os.Getpid(),
		StartedAt:       time.Now().UTC(),
		HTTPAddr:        s.addr,
		MCPHTTPAddr:     s.opts.MCPHTTPAddr,
		Token:           s.token,
		URIScheme:       URIScheme,
		Capabilities:    append([]string(nil), DefaultCapabilities...),
	}
	if s.native != nil {
		hs.NativeIPC = &NativeIPCInfo{
			Protocol:  asterlink.ProtocolName,
			Transport: "unix",
			Address:   s.native.SocketPath(),
		}
	}
	return hs
}

// ActiveCallback returns a copy of the currently registered HTTP insertion callback, if any.
func (s *Server) ActiveCallback() *InsertCallback {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeCallback == nil {
		return nil
	}
	cp := *s.activeCallback
	return &cp
}

// BroadcastEvent fans out an event to ALL native AsterLink peers AND HTTP SSE subscribers.
func (s *Server) BroadcastEvent(event string, payload any) {
	if s.native != nil {
		s.native.BroadcastEvent(event, payload)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ev := SSEEvent{
		ID:    s.sseSeq.Add(1),
		Event: event,
		Data:  data,
	}
	s.sseMu.Lock()
	for ch := range s.clients {
		select {
		case ch <- ev:
		default:
		}
	}
	s.sseMu.Unlock()
}

// Close gracefully stops both AsterLink UDS and HTTP bridge and removes companion.json if owned.
func (s *Server) Close(ctx context.Context) error {
	if s.opts.HandshakePath != "" {
		_ = RemoveHandshakeIfOwned(s.opts.HandshakePath, os.Getpid(), s.token)
	}
	if s.native != nil {
		_ = s.native.Close()
	}
	s.sseMu.Lock()
	for ch := range s.clients {
		delete(s.clients, ch)
		close(ch)
	}
	s.sseMu.Unlock()
	if s.httpSrv != nil {
		return s.httpSrv.Shutdown(ctx)
	}
	return nil
}

// --- Shared Core Operations (used identically by AsterLink v1 and HTTP/SSE bridge) ---

func (s *Server) snapshotStateMap() any {
	s.mu.Lock()
	snap := s.dock.Snapshot()
	tab := s.activeTab
	citeKey := s.activeCiteKey
	s.mu.Unlock()
	projectHint, basketKeys := s.opts.Backend.BasketSnapshot()
	if basketKeys == nil {
		basketKeys = []string{}
	}
	return map[string]any{
		"float_state":     snap.State,
		"pinned":          snap.Pinned,
		"active_tab":      tab,
		"active_cite_key": citeKey,
		"project_hint":    projectHint,
		"basket":          basketKeys,
	}
}

func (s *Server) applySummon(req SummonRequest) (DockSnapshot, TabID, string) {
	workArea := s.opts.Backend.WorkArea()
	s.mu.Lock()
	snap := s.dock.Summon(req, workArea)
	if req.Intent != nil {
		if req.Intent.Tab != "" {
			s.activeTab = req.Intent.Tab
		} else if req.Intent.CiteKey != "" {
			s.activeTab = TabPaper
		} else if req.Intent.Query != "" {
			s.activeTab = TabSearch
		}
		if req.Intent.CiteKey != "" {
			s.activeCiteKey = req.Intent.CiteKey
		}
	}
	if req.Callback != nil {
		cp := *req.Callback
		s.activeCallback = &cp
	}
	tab := s.activeTab
	citeKey := s.activeCiteKey
	s.mu.Unlock()

	s.opts.Backend.OnSummon(req, snap)
	s.BroadcastEvent("float.state", map[string]any{
		"state":      snap.State,
		"pinned":     snap.Pinned,
		"active_tab": tab,
	})
	if citeKey != "" {
		page := 0
		figID := ""
		if req.Intent != nil {
			page = req.Intent.Page
			figID = req.Intent.FigureID
		}
		s.BroadcastEvent("paper.focused", map[string]any{
			"cite_key":  citeKey,
			"page":      page,
			"figure_id": figID,
		})
	}
	return snap, tab, citeKey
}

func (s *Server) applyAnchor(req AnchorRequest) (DockSnapshot, bool) {
	workArea := s.opts.Backend.WorkArea()
	s.mu.Lock()
	snap, changed := s.dock.Anchor(req, workArea)
	s.mu.Unlock()
	if changed {
		s.opts.Backend.OnAnchor(req, snap)
	}
	return snap, changed
}

func (s *Server) applyHide() DockSnapshot {
	s.mu.Lock()
	snap := s.dock.Hide()
	tab := s.activeTab
	s.mu.Unlock()
	s.opts.Backend.OnHide(snap)
	s.BroadcastEvent("float.state", map[string]any{
		"state":      snap.State,
		"pinned":     snap.Pinned,
		"active_tab": tab,
	})
	return snap
}

func (s *Server) applyExpand(req ExpandRequest) ExpandRequest {
	s.mu.Lock()
	if req.CiteKey == "" {
		req.CiteKey = s.activeCiteKey
	}
	s.mu.Unlock()
	s.opts.Backend.OnExpand(req)
	return req
}

// --- Native AsterLink v1 RPC & Event Registration ---

func (s *Server) registerNativeHandlers(ns *asterlink.Server) {
	ns.HandleRequest("float.summon", func(_ context.Context, peer *asterlink.Session, body json.RawMessage) (any, error) {
		var req SummonRequest
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: err.Error()}
			}
		}
		if req.Host == nil {
			h := peer.Hello()
			req.Host = &HostDescriptor{App: h.App, WindowID: h.WindowID}
		} else {
			if req.Host.App == "" {
				req.Host.App = peer.Hello().App
			}
			if req.Host.WindowID == "" {
				req.Host.WindowID = peer.Hello().WindowID
			}
		}
		snap, tab, citeKey := s.applySummon(req)
		return map[string]any{
			"ok":              true,
			"state":           snap.State,
			"bounds":          snap.FloatBounds,
			"active_tab":      tab,
			"active_cite_key": citeKey,
		}, nil
	})

	ns.HandleRequest("float.hide", func(_ context.Context, _ *asterlink.Session, _ json.RawMessage) (any, error) {
		snap := s.applyHide()
		return map[string]any{"ok": true, "state": snap.State}, nil
	})

	ns.HandleRequest("float.expand", func(_ context.Context, _ *asterlink.Session, body json.RawMessage) (any, error) {
		var req ExpandRequest
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: err.Error()}
			}
		}
		req = s.applyExpand(req)
		return map[string]any{"ok": true, "cite_key": req.CiteKey, "page": req.Page}, nil
	})

	ns.HandleRequest("cite.suggest", func(ctx context.Context, _ *asterlink.Session, body json.RawMessage) (any, error) {
		started := time.Now()
		var req struct {
			Query string `json:"q"`
			Limit int    `json:"limit"`
			Mode  string `json:"mode"`
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: err.Error()}
			}
		}
		if req.Limit <= 0 {
			req.Limit = 8
		}
		req.Limit = min(req.Limit, 30)
		if req.Mode == "" {
			req.Mode = "auto"
		}
		items, eff, err := s.opts.Backend.SuggestCitations(ctx, strings.TrimSpace(req.Query), req.Limit, req.Mode)
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []engine.CiteSuggestion{}
		}
		return CiteSuggestResponse{
			Ok:            true,
			Query:         req.Query,
			ModeEffective: eff,
			DurationMS:    time.Since(started).Milliseconds(),
			Items:         items,
		}, nil
	})

	ns.HandleRequest("paper.card", func(ctx context.Context, _ *asterlink.Session, body json.RawMessage) (any, error) {
		var req struct {
			CiteKey string `json:"cite_key"`
		}
		if err := json.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.CiteKey) == "" {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: "cite_key is required"}
		}
		card, err := s.opts.Backend.GetPaperCard(ctx, strings.TrimSpace(req.CiteKey))
		if err != nil {
			return nil, err
		}
		if card == nil {
			return nil, &asterlink.WireError{Code: "NOT_FOUND", Message: "paper not found"}
		}
		return PaperCardResponse{Ok: true, Card: card}, nil
	})

	// Zero-Base64 binary figure transfer over FrameBinary!
	ns.HandleRequest("paper.figure_bytes", func(ctx context.Context, _ *asterlink.Session, body json.RawMessage) (any, error) {
		var req struct {
			CiteKey  string `json:"cite_key"`
			FigureID string `json:"figure_id"`
		}
		if err := json.Unmarshal(body, &req); err != nil || req.CiteKey == "" || req.FigureID == "" {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: "cite_key and figure_id are required"}
		}
		card, err := s.opts.Backend.GetPaperCard(ctx, strings.TrimSpace(req.CiteKey))
		if err != nil {
			return nil, err
		}
		if card == nil {
			return nil, &asterlink.WireError{Code: "NOT_FOUND", Message: "paper not found"}
		}
		for _, fig := range card.Figures {
			if fig.ID == req.FigureID {
				p := fig.FullPath
				if p == "" {
					p = fig.ThumbPath
				}
				if p == "" {
					return nil, &asterlink.WireError{Code: "NOT_FOUND", Message: "figure asset path missing"}
				}
				raw, rerr := os.ReadFile(p)
				if rerr != nil {
					return nil, &asterlink.WireError{Code: "NOT_FOUND", Message: "figure asset unreadable"}
				}
				ct := "image/png"
				switch strings.ToLower(filepath.Ext(p)) {
				case ".jpg", ".jpeg":
					ct = "image/jpeg"
				case ".webp":
					ct = "image/webp"
				}
				return &asterlink.BinaryResponse{
					Meta:        fig,
					ContentType: ct,
					Data:        raw,
				}, nil
			}
		}
		return nil, &asterlink.WireError{Code: "NOT_FOUND", Message: "figure not found"}
	})

	ns.HandleRequest("paper.uri.open", func(_ context.Context, peer *asterlink.Session, body json.RawMessage) (any, error) {
		var req struct {
			URI   string `json:"uri"`
			Focus string `json:"focus,omitempty"`
		}
		if err := json.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.URI) == "" {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: "uri is required"}
		}
		parsed, err := ParsePaperURI(req.URI)
		if err != nil {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: err.Error()}
		}
		intent := parsed.ToSummonIntent()
		h := peer.Hello()
		focus := req.Focus
		if focus == "" {
			focus = "inactive"
		}
		snap, tab, citeKey := s.applySummon(SummonRequest{
			Host:   &HostDescriptor{App: h.App, WindowID: h.WindowID},
			Focus:  focus,
			Intent: &intent,
		})
		return map[string]any{
			"ok":              true,
			"kind":            parsed.Kind,
			"state":           snap.State,
			"active_tab":      tab,
			"active_cite_key": citeKey,
		}, nil
	})

	// Bidirectional real-time native events from connected hosts (AsterLab, etc.).
	ns.OnEvent(func(peer *asterlink.Session, ev asterlink.EventEnvelope) {
		switch ev.Topic {
		case "host.anchor":
			var req AnchorRequest
			if json.Unmarshal(ev.Body, &req) == nil {
				if req.WindowID == "" {
					req.WindowID = peer.Hello().WindowID
				}
				s.applyAnchor(req)
			}
		case "host.theme":
			if h, ok := s.opts.Backend.(ThemeSyncHandler); ok {
				var ts asterlink.ThemeSyncEvent
				if json.Unmarshal(ev.Body, &ts) == nil {
					h.OnThemeSync(ts)
				}
			}
		case "host.context":
			if h, ok := s.opts.Backend.(HostContextHandler); ok {
				var hc asterlink.HostContextEvent
				if json.Unmarshal(ev.Body, &hc) == nil {
					h.OnHostContext(hc)
				}
			}
		}
	})

	s.registerNativeSDKHandlers(ns)
}

func (s *Server) handleNativeConnect(peer *asterlink.Session) {
	if h, ok := s.opts.Backend.(PeerPresenceHandler); ok {
		hello := peer.Hello()
		h.OnPeerConnected(hello.App, hello.WindowID)
	}
}

func (s *Server) handleNativeDisconnect(peer *asterlink.Session) {
	hello := peer.Hello()
	// If the docked native host crashes or exits without sending `closed`,
	// cleanly release/hide the magnetic dock immediately.
	if hello.WindowID != "" {
		s.applyAnchor(AnchorRequest{WindowID: hello.WindowID, State: "closed"})
	}
	if h, ok := s.opts.Backend.(PeerPresenceHandler); ok {
		h.OnPeerDisconnected(hello.App, hello.WindowID)
	}
}

// --- Loopback HTTP/SSE Bridge (3rd-Party Compatibility Layer) ---

func ensureLoopbackBindAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen addr %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("companion server refuses non-loopback bind %q", addr)
	}
	return nil
}

func isLoopbackHostHeader(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	host := h
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		host = parsedHost
	} else {
		host = strings.Trim(h, "[]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHostHeader(r.Host) {
			writeError(w, http.StatusForbidden, "FORBIDDEN_HOST", "non-loopback Host header rejected")
			return
		}
		if strings.TrimSpace(r.Header.Get("Origin")) != "" {
			writeError(w, http.StatusForbidden, "FORBIDDEN_ORIGIN", "browser cross-origin requests are not permitted")
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing Bearer token")
			return
		}
		provided := strings.TrimPrefix(auth, "Bearer ")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid Bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	snap := s.dock.Snapshot()
	tab := s.activeTab
	citeKey := s.activeCiteKey
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, HealthResponse{
		Ok:              true,
		ProtocolVersion: ProtocolVersion,
		PID:             os.Getpid(),
		FloatState:      snap.State,
		Pinned:          snap.Pinned,
		ActiveTab:       tab,
		ActiveCiteKey:   citeKey,
	})
}

func (s *Server) handleSummon(w http.ResponseWriter, r *http.Request) {
	var req SummonRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	if req.Callback != nil && strings.TrimSpace(req.Callback.InsertURL) != "" {
		if _, err := engine.ValidateLoopbackURL(req.Callback.InsertURL); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_CALLBACK", err.Error())
			return
		}
	}
	snap, tab, citeKey := s.applySummon(req)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"state":           snap.State,
		"bounds":          snap.FloatBounds,
		"active_tab":      tab,
		"active_cite_key": citeKey,
	})
}

func (s *Server) handleAnchor(w http.ResponseWriter, r *http.Request) {
	var req AnchorRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	if strings.TrimSpace(req.WindowID) == "" || strings.TrimSpace(req.State) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "window_id and state are required")
		return
	}
	snap, changed := s.applyAnchor(req)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"applied": changed,
		"state":   snap.State,
		"bounds":  snap.FloatBounds,
	})
}

func (s *Server) handleHide(w http.ResponseWriter, _ *http.Request) {
	snap := s.applyHide()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": snap.State})
}

func (s *Server) handleExpand(w http.ResponseWriter, r *http.Request) {
	var req ExpandRequest
	if r.ContentLength != 0 {
		if err := decodeJSONBody(r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
			return
		}
	}
	req = s.applyExpand(req)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"cite_key": req.CiteKey,
		"page":     req.Page,
	})
}

func (s *Server) handleCiteSuggest(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "" {
		mode = "auto"
	}
	limit := 8
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		if n, err := strconv.Atoi(rawLim); err == nil && n > 0 {
			limit = min(n, 30)
		}
	}

	items, effective, err := s.opts.Backend.SuggestCitations(r.Context(), q, limit, mode)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if items == nil {
		items = []engine.CiteSuggestion{}
	}
	if effective == "" {
		effective = mode
	}
	writeJSON(w, http.StatusOK, CiteSuggestResponse{
		Ok:            true,
		Query:         q,
		ModeEffective: effective,
		DurationMS:    time.Since(started).Milliseconds(),
		Items:         items,
	})
}

func (s *Server) handlePaperCard(w http.ResponseWriter, r *http.Request) {
	citeKey := strings.TrimSpace(r.PathValue("cite_key"))
	if citeKey == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "cite_key is required")
		return
	}
	card, err := s.opts.Backend.GetPaperCard(r.Context(), citeKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if card == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "paper not found")
		return
	}
	writeJSON(w, http.StatusOK, PaperCardResponse{Ok: true, Card: card})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan SSEEvent, 32)
	s.sseMu.Lock()
	s.clients[ch] = struct{}{}
	s.sseMu.Unlock()
	defer func() {
		s.sseMu.Lock()
		delete(s.clients, ch)
		s.sseMu.Unlock()
	}()

	initPayload, _ := json.Marshal(s.snapshotStateMap())
	_, _ = fmt.Fprintf(w, "retry: 1500\nid: %d\nevent: snapshot\ndata: %s\n\n", s.sseSeq.Add(1), initPayload)
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Event, ev.Data)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	limited := io.LimitReader(r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(limited)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"ok": false,
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
}
