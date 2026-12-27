package asterlink

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Hello is sent by a connecting peer (e.g. AsterLab) as FrameHello.
type Hello struct {
	App             string   `json:"app"` // e.g. "asterlab", "asternous", "paperforge-cli"
	AppVersion      string   `json:"app_version,omitempty"`
	PID             int      `json:"pid"`
	WindowID        string   `json:"window_id,omitempty"`
	OSWindowHandle  uint64   `json:"os_window_handle,omitempty"` // HWND / CGWindowID / X11 Window
	Token           string   `json:"token"`
	PreferredFormat string   `json:"preferred_format,omitempty"` // "markdown" | "latex" | "plain" | "bibtex"
	Capabilities    []string `json:"capabilities,omitempty"`
}

// HelloAck is returned by the server as FrameHelloAck.
type HelloAck struct {
	Ok            bool            `json:"ok"`
	PeerID        string          `json:"peer_id,omitempty"`
	ServerApp     string          `json:"server_app,omitempty"`
	ServerVersion string          `json:"server_version,omitempty"`
	ServerPID     int             `json:"server_pid,omitempty"`
	Capabilities  []string        `json:"capabilities,omitempty"`
	InitialState  json.RawMessage `json:"initial_state,omitempty"`
	Error         string          `json:"error,omitempty"`
}

// RequestEnvelope is the JSON payload inside FrameRequest.
type RequestEnvelope struct {
	Method string          `json:"method"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// ResponseEnvelope is the JSON payload inside FrameResponse.
type ResponseEnvelope struct {
	Ok          bool            `json:"ok"`
	Body        json.RawMessage `json:"body,omitempty"`
	Error       *WireError      `json:"error,omitempty"`
	HasBinary   bool            `json:"has_binary,omitempty"`
	ContentType string          `json:"content_type,omitempty"`
	BinaryBytes int             `json:"binary_bytes,omitempty"`
}

// WireError is a structured RPC error carried inside ResponseEnvelope.
type WireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *WireError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("asterlink %s: %s", e.Code, e.Message)
	}
	return e.Message
}

// EventEnvelope is the JSON payload inside FrameEvent.
type EventEnvelope struct {
	Topic string          `json:"topic"`
	Seq   uint64          `json:"seq,omitempty"`
	Body  json.RawMessage `json:"body,omitempty"`
}

// ThemeSyncEvent keeps AsterLab and PaperForge Desktop visually synchronized on the same frame.
type ThemeSyncEvent struct {
	Preset      string  `json:"preset"` // "paper" | "warm" | "amber" | "zinc" | "darkroom"
	Dark        bool    `json:"dark"`
	LiquidGlass bool    `json:"liquid_glass"`
	TextScale   float32 `json:"text_scale,omitempty"`
}

// HostContextEvent lets AsterLab prewarm PaperForge's Active Paper Card & Citation Basket in RAM.
type HostContextEvent struct {
	WindowID    string `json:"window_id,omitempty"`
	ProjectHint string `json:"project_hint,omitempty"`
	CiteKey     string `json:"cite_key,omitempty"`
	FilePath    string `json:"file_path,omitempty"`
}

// BinaryResponse allows an RPC handler to return both JSON metadata and raw binary
// bytes (e.g. PNG/WebP figure crop or PDF tile) without Base64 overhead.
type BinaryResponse struct {
	Meta        any
	ContentType string
	Data        []byte
}

// CallResult holds the JSON body plus optional raw binary payload returned by CallWithBinary.
type CallResult struct {
	Body        json.RawMessage
	ContentType string
	Binary      []byte
}

// RequestHandler handles an incoming FrameRequest on a full-duplex Session.
// Returning *BinaryResponse streams raw bytes via FrameBinary right after FrameResponse.
type RequestHandler func(ctx context.Context, peer *Session, body json.RawMessage) (any, error)

// EventHandler handles an incoming FrameEvent on a Session.
type EventHandler func(peer *Session, ev EventEnvelope)

type pendingCall struct {
	respCh    chan callReply
	hasBinary bool
	ct        string
	body      json.RawMessage
	buf       []byte
}

type callReply struct {
	res CallResult
	err error
}

// Session is a full-duplex, multiplexed AsterLink v1 connection. Both server-side
// accepted peers and client-side dialed peers share the exact same Session type,
// enabling true symmetric RPCs (e.g., AsterLab -> PaperForge `float.summon` AND
// PaperForge -> AsterLab `host.insert` on the exact same live socket).
type Session struct {
	peerID string
	hello  Hello
	conn   net.Conn

	writeMu sync.Mutex
	nextID  atomic.Uint32
	evSeq   atomic.Uint64

	handlerMu  sync.RWMutex
	reqHandler map[string]RequestHandler
	evHandlers []EventHandler
	onClose    func(*Session)

	pendMu   sync.Mutex
	pending  map[uint32]*pendingCall
	inFlight map[uint32]context.CancelFunc

	closed   atomic.Bool
	closedCh chan struct{}
}

func newSession(peerID string, hello Hello, conn net.Conn) *Session {
	s := &Session{
		peerID:     peerID,
		hello:      hello,
		conn:       conn,
		reqHandler: make(map[string]RequestHandler),
		pending:    make(map[uint32]*pendingCall),
		inFlight:   make(map[uint32]context.CancelFunc),
		closedCh:   make(chan struct{}),
	}
	return s
}

// PeerID returns the server-assigned unique session identifier.
func (s *Session) PeerID() string { return s.peerID }

// Hello returns the peer's handshake metadata (app, pid, window_id, preferred_format).
func (s *Session) Hello() Hello { return s.hello }

// Done closes when the underlying connection terminates.
func (s *Session) Done() <-chan struct{} { return s.closedCh }

// HandleRequest registers an RPC handler for method on this full-duplex session.
func (s *Session) HandleRequest(method string, fn RequestHandler) {
	s.handlerMu.Lock()
	s.reqHandler[method] = fn
	s.handlerMu.Unlock()
}

// OnEvent registers an event listener for incoming FrameEvent frames.
func (s *Session) OnEvent(fn EventHandler) {
	s.handlerMu.Lock()
	s.evHandlers = append(s.evHandlers, fn)
	s.handlerMu.Unlock()
}

// OnClose registers a callback invoked once when the session disconnects.
func (s *Session) OnClose(fn func(*Session)) {
	s.handlerMu.Lock()
	s.onClose = fn
	s.handlerMu.Unlock()
}

// Call invokes a remote RPC method and decodes its JSON response body into out (if non-nil).
func (s *Session) Call(ctx context.Context, method string, body any, out any) error {
	res, err := s.CallWithBinary(ctx, method, body)
	if err != nil {
		return err
	}
	if out != nil && len(res.Body) > 0 {
		if err := json.Unmarshal(res.Body, out); err != nil {
			return fmt.Errorf("asterlink decode %s response: %w", method, err)
		}
	}
	return nil
}

// CallWithBinary invokes a remote RPC method and returns both JSON body and optional
// zero-Base64 raw binary payload streamed via FrameBinary.
func (s *Session) CallWithBinary(ctx context.Context, method string, body any) (CallResult, error) {
	if s.closed.Load() {
		return CallResult{}, errors.New("asterlink: session closed")
	}
	var rawBody json.RawMessage
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return CallResult{}, fmt.Errorf("asterlink marshal %s body: %w", method, err)
		}
		rawBody = b
	}
	payload, err := json.Marshal(RequestEnvelope{Method: method, Body: rawBody})
	if err != nil {
		return CallResult{}, err
	}

	streamID := s.nextID.Add(1)
	if streamID == 0 {
		streamID = s.nextID.Add(1)
	}
	pc := &pendingCall{respCh: make(chan callReply, 1)}

	s.pendMu.Lock()
	if s.closed.Load() {
		s.pendMu.Unlock()
		return CallResult{}, errors.New("asterlink: session closed")
	}
	s.pending[streamID] = pc
	s.pendMu.Unlock()

	if err := s.writeFrame(Frame{Type: FrameRequest, StreamID: streamID, Payload: payload}); err != nil {
		s.pendMu.Lock()
		delete(s.pending, streamID)
		s.pendMu.Unlock()
		return CallResult{}, err
	}

	select {
	case rep := <-pc.respCh:
		return rep.res, rep.err
	case <-ctx.Done():
		s.pendMu.Lock()
		delete(s.pending, streamID)
		s.pendMu.Unlock()
		// Propagate cancellation immediately across the wire!
		_ = s.writeFrame(Frame{Type: FrameCancel, StreamID: streamID})
		return CallResult{}, ctx.Err()
	case <-s.closedCh:
		return CallResult{}, errors.New("asterlink: connection closed")
	}
}

// SendEvent pushes a fire-and-forget FrameEvent to the remote peer.
func (s *Session) SendEvent(topic string, body any) error {
	if s.closed.Load() {
		return errors.New("asterlink: session closed")
	}
	var raw json.RawMessage
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		raw = b
	}
	payload, err := json.Marshal(EventEnvelope{
		Topic: topic,
		Seq:   s.evSeq.Add(1),
		Body:  raw,
	})
	if err != nil {
		return err
	}
	return s.writeFrame(Frame{Type: FrameEvent, StreamID: 0, Payload: payload})
}

// Ping sends a lightweight keepalive probe.
func (s *Session) Ping() error {
	return s.writeFrame(Frame{Type: FramePing})
}

// Close closes the underlying socket and terminates the session loop.
func (s *Session) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	return s.conn.Close()
}

func (s *Session) writeFrame(f Frame) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return WriteFrame(s.conn, f)
}

func (s *Session) startReadLoop() {
	go s.readLoop()
}

func (s *Session) readLoop() {
	defer func() {
		s.closed.Store(true)
		_ = s.conn.Close()
		s.pendMu.Lock()
		for id, pc := range s.pending {
			delete(s.pending, id)
			select {
			case pc.respCh <- callReply{err: io.EOF}:
			default:
			}
		}
		for id, cancel := range s.inFlight {
			delete(s.inFlight, id)
			cancel()
		}
		s.pendMu.Unlock()
		close(s.closedCh)

		s.handlerMu.RLock()
		cb := s.onClose
		s.handlerMu.RUnlock()
		if cb != nil {
			cb(s)
		}
	}()

	for {
		f, err := ReadFrame(s.conn)
		if err != nil {
			return
		}
		switch f.Type {
		case FramePing:
			_ = s.writeFrame(Frame{Type: FramePong, StreamID: f.StreamID, Payload: f.Payload})
		case FramePong:
			// Keepalive acknowledged.
		case FrameCancel:
			s.pendMu.Lock()
			if cancel, ok := s.inFlight[f.StreamID]; ok {
				delete(s.inFlight, f.StreamID)
				cancel()
			}
			s.pendMu.Unlock()
		case FrameEvent:
			var ev EventEnvelope
			if json.Unmarshal(f.Payload, &ev) == nil {
				s.handlerMu.RLock()
				handlers := append([]EventHandler(nil), s.evHandlers...)
				s.handlerMu.RUnlock()
				for _, h := range handlers {
					h(s, ev)
				}
			}
		case FrameRequest:
			s.dispatchIncomingRequest(f)
		case FrameResponse:
			s.handleIncomingResponse(f)
		case FrameBinary:
			s.handleIncomingBinary(f)
		}
	}
}

func (s *Session) dispatchIncomingRequest(f Frame) {
	var req RequestEnvelope
	if err := json.Unmarshal(f.Payload, &req); err != nil {
		s.sendErrorResponse(f.StreamID, "INVALID_INPUT", "malformed request envelope")
		return
	}
	s.handlerMu.RLock()
	handler := s.reqHandler[req.Method]
	s.handlerMu.RUnlock()
	if handler == nil {
		s.sendErrorResponse(f.StreamID, "NOT_FOUND", fmt.Sprintf("unknown method %q", req.Method))
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.pendMu.Lock()
	s.inFlight[f.StreamID] = cancel
	s.pendMu.Unlock()

	go func() {
		defer func() {
			s.pendMu.Lock()
			delete(s.inFlight, f.StreamID)
			s.pendMu.Unlock()
			cancel()
		}()

		val, err := handler(ctx, s, req.Body)
		if err != nil {
			var we *WireError
			if errors.As(err, &we) {
				s.sendErrorResponse(f.StreamID, we.Code, we.Message)
			} else if errors.Is(err, context.Canceled) {
				s.sendErrorResponse(f.StreamID, "CANCELLED", "request cancelled")
			} else {
				s.sendErrorResponse(f.StreamID, "INTERNAL", err.Error())
			}
			return
		}

		if binResp, ok := val.(*BinaryResponse); ok && binResp != nil {
			var metaRaw json.RawMessage
			if binResp.Meta != nil {
				metaRaw, _ = json.Marshal(binResp.Meta)
			}
			env := ResponseEnvelope{
				Ok:          true,
				Body:        metaRaw,
				HasBinary:   true,
				ContentType: binResp.ContentType,
				BinaryBytes: len(binResp.Data),
			}
			payload, _ := json.Marshal(env)
			// Write response header and binary chunk atomically under writeMu so frames stay ordered.
			s.writeMu.Lock()
			_ = WriteFrame(s.conn, Frame{Type: FrameResponse, StreamID: f.StreamID, Payload: payload})
			_ = WriteFrame(s.conn, Frame{
				Type:     FrameBinary,
				Flags:    FlagEndOfStream,
				StreamID: f.StreamID,
				Payload:  binResp.Data,
			})
			s.writeMu.Unlock()
			return
		}

		var bodyRaw json.RawMessage
		if val != nil {
			b, merr := json.Marshal(val)
			if merr != nil {
				s.sendErrorResponse(f.StreamID, "INTERNAL", merr.Error())
				return
			}
			bodyRaw = b
		}
		payload, _ := json.Marshal(ResponseEnvelope{Ok: true, Body: bodyRaw})
		_ = s.writeFrame(Frame{Type: FrameResponse, StreamID: f.StreamID, Payload: payload})
	}()
}

func (s *Session) sendErrorResponse(streamID uint32, code, msg string) {
	payload, _ := json.Marshal(ResponseEnvelope{
		Ok:    false,
		Error: &WireError{Code: code, Message: msg},
	})
	_ = s.writeFrame(Frame{Type: FrameResponse, Flags: FlagError, StreamID: streamID, Payload: payload})
}

func (s *Session) handleIncomingResponse(f Frame) {
	var env ResponseEnvelope
	if err := json.Unmarshal(f.Payload, &env); err != nil {
		s.pendMu.Lock()
		if pc, ok := s.pending[f.StreamID]; ok {
			delete(s.pending, f.StreamID)
			pc.respCh <- callReply{err: fmt.Errorf("asterlink malformed response: %w", err)}
		}
		s.pendMu.Unlock()
		return
	}

	s.pendMu.Lock()
	pc, ok := s.pending[f.StreamID]
	if !ok {
		s.pendMu.Unlock()
		return
	}
	if !env.Ok {
		delete(s.pending, f.StreamID)
		s.pendMu.Unlock()
		err := env.Error
		if err == nil {
			err = &WireError{Code: "INTERNAL", Message: "remote returned ok=false"}
		}
		pc.respCh <- callReply{err: err}
		return
	}
	if env.HasBinary {
		pc.hasBinary = true
		pc.ct = env.ContentType
		pc.body = env.Body
		if env.BinaryBytes > 0 {
			pc.buf = make([]byte, 0, env.BinaryBytes)
		}
		s.pendMu.Unlock()
		return
	}
	delete(s.pending, f.StreamID)
	s.pendMu.Unlock()
	pc.respCh <- callReply{res: CallResult{Body: env.Body}}
}

func (s *Session) handleIncomingBinary(f Frame) {
	s.pendMu.Lock()
	pc, ok := s.pending[f.StreamID]
	if !ok || !pc.hasBinary {
		s.pendMu.Unlock()
		return
	}
	pc.buf = append(pc.buf, f.Payload...)
	if f.Flags&FlagEndOfStream == 0 {
		s.pendMu.Unlock()
		return
	}
	delete(s.pending, f.StreamID)
	res := CallResult{
		Body:        pc.body,
		ContentType: pc.ct,
		Binary:      pc.buf,
	}
	s.pendMu.Unlock()
	pc.respCh <- callReply{res: res}
}

// ServerOptions configures an AsterLink v1 Unix Domain Socket server.
type ServerOptions struct {
	SocketPath    string
	Token         string
	ServerApp     string
	ServerVersion string
	Capabilities  []string
	InitialState  func() any
	OnConnect     func(*Session)
	OnDisconnect  func(*Session)
}

// Server accepts authenticated full-duplex AsterLink v1 peers over a 0600 Unix Domain Socket.
type Server struct {
	opts     ServerOptions
	listener net.Listener
	peerSeq  atomic.Uint64

	handlerMu  sync.RWMutex
	reqHandler map[string]RequestHandler
	evHandlers []EventHandler

	peersMu sync.RWMutex
	peers   map[string]*Session
}

// DefaultSocketPath returns ~/.paperforge/run/asterlink.sock.
func DefaultSocketPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".paperforge", "run", "asterlink.sock"), nil
}

// Listen starts an AsterLink v1 native Unix Domain Socket server with 0600 permissions.
func Listen(opts ServerOptions) (*Server, error) {
	sock := strings.TrimSpace(opts.SocketPath)
	if sock == "" {
		var err error
		sock, err = DefaultSocketPath()
		if err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("asterlink server requires non-empty Token")
	}
	if opts.ServerApp == "" {
		opts.ServerApp = "paperforge-desktop"
	}

	dir := filepath.Dir(sock)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create asterlink socket dir: %w", err)
	}
	// Remove stale socket file if no live listener responds.
	if _, err := os.Stat(sock); err == nil {
		if testConn, dialErr := net.DialTimeout("unix", sock, 200*time.Millisecond); dialErr == nil {
			_ = testConn.Close()
			return nil, fmt.Errorf("asterlink socket already active at %s", sock)
		}
		_ = os.Remove(sock)
	}

	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, fmt.Errorf("listen asterlink unix socket %s: %w", sock, err)
	}
	_ = os.Chmod(sock, 0o600)

	opts.SocketPath = sock
	s := &Server{
		opts:       opts,
		listener:   ln,
		reqHandler: make(map[string]RequestHandler),
		peers:      make(map[string]*Session),
	}
	go s.acceptLoop()
	return s, nil
}

// SocketPath returns the bound Unix Domain Socket path.
func (s *Server) SocketPath() string { return s.opts.SocketPath }

// HandleRequest registers a server-side RPC handler inherited by all connected peers.
func (s *Server) HandleRequest(method string, fn RequestHandler) {
	s.handlerMu.Lock()
	s.reqHandler[method] = fn
	s.handlerMu.Unlock()

	s.peersMu.RLock()
	for _, p := range s.peers {
		p.HandleRequest(method, fn)
	}
	s.peersMu.RUnlock()
}

// OnEvent registers an event listener invoked for events from any connected peer.
func (s *Server) OnEvent(fn EventHandler) {
	s.handlerMu.Lock()
	s.evHandlers = append(s.evHandlers, fn)
	s.handlerMu.Unlock()

	s.peersMu.RLock()
	for _, p := range s.peers {
		p.OnEvent(fn)
	}
	s.peersMu.RUnlock()
}

// BroadcastEvent sends an event to all currently connected native peers.
func (s *Server) BroadcastEvent(topic string, body any) {
	s.peersMu.RLock()
	peers := make([]*Session, 0, len(s.peers))
	for _, p := range s.peers {
		peers = append(peers, p)
	}
	s.peersMu.RUnlock()
	for _, p := range peers {
		_ = p.SendEvent(topic, body)
	}
}

// PeerByWindow returns the live connected peer matching host windowID (or app fallback).
func (s *Server) PeerByWindow(windowID, app string) *Session {
	s.peersMu.RLock()
	defer s.peersMu.RUnlock()
	var fallback *Session
	for _, p := range s.peers {
		if windowID != "" && p.hello.WindowID == windowID {
			return p
		}
		if app != "" && strings.EqualFold(p.hello.App, app) && fallback == nil {
			fallback = p
		}
	}
	return fallback
}

// Peers returns a snapshot slice of all connected native sessions.
func (s *Server) Peers() []*Session {
	s.peersMu.RLock()
	defer s.peersMu.RUnlock()
	out := make([]*Session, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	return out
}

// Close stops accepting new peers, closes active sessions, and removes the socket file.
func (s *Server) Close() error {
	err := s.listener.Close()
	s.peersMu.Lock()
	for id, p := range s.peers {
		delete(s.peers, id)
		_ = p.Close()
	}
	s.peersMu.Unlock()
	_ = os.Remove(s.opts.SocketPath)
	return err
}

func (s *Server) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handshakeAndServe(conn)
	}
}

func (s *Server) handshakeAndServe(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	f, err := ReadFrame(conn)
	if err != nil || f.Type != FrameHello {
		_ = conn.Close()
		return
	}
	var hello Hello
	if err := json.Unmarshal(f.Payload, &hello); err != nil {
		_ = conn.Close()
		return
	}
	if subtle.ConstantTimeCompare([]byte(hello.Token), []byte(s.opts.Token)) != 1 {
		ack, _ := json.Marshal(HelloAck{Ok: false, Error: "unauthorized token"})
		_ = WriteFrame(conn, Frame{Type: FrameHelloAck, Flags: FlagError, Payload: ack})
		_ = conn.Close()
		return
	}

	peerID := fmt.Sprintf("peer-%d", s.peerSeq.Add(1))
	var initRaw json.RawMessage
	if s.opts.InitialState != nil {
		initRaw, _ = json.Marshal(s.opts.InitialState())
	}
	ackPayload, _ := json.Marshal(HelloAck{
		Ok:            true,
		PeerID:        peerID,
		ServerApp:     s.opts.ServerApp,
		ServerVersion: s.opts.ServerVersion,
		ServerPID:     os.Getpid(),
		Capabilities:  s.opts.Capabilities,
		InitialState:  initRaw,
	})
	if err := WriteFrame(conn, Frame{Type: FrameHelloAck, Payload: ackPayload}); err != nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})

	sess := newSession(peerID, hello, conn)
	s.handlerMu.RLock()
	for m, h := range s.reqHandler {
		sess.HandleRequest(m, h)
	}
	for _, eh := range s.evHandlers {
		sess.OnEvent(eh)
	}
	s.handlerMu.RUnlock()

	sess.OnClose(func(closed *Session) {
		s.peersMu.Lock()
		delete(s.peers, closed.peerID)
		s.peersMu.Unlock()
		if s.opts.OnDisconnect != nil {
			s.opts.OnDisconnect(closed)
		}
	})

	s.peersMu.Lock()
	s.peers[peerID] = sess
	s.peersMu.Unlock()

	if s.opts.OnConnect != nil {
		s.opts.OnConnect(sess)
	}
	sess.startReadLoop()
}

// Dial connects to an AsterLink v1 Unix Domain Socket server and completes FrameHello/Ack.
func Dial(ctx context.Context, socketPath string, hello Hello) (*Session, HelloAck, error) {
	if hello.PID == 0 {
		hello.PID = os.Getpid()
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, HelloAck{}, fmt.Errorf("dial asterlink %s: %w", socketPath, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	}

	payload, err := json.Marshal(hello)
	if err != nil {
		_ = conn.Close()
		return nil, HelloAck{}, err
	}
	if err := WriteFrame(conn, Frame{Type: FrameHello, Payload: payload}); err != nil {
		_ = conn.Close()
		return nil, HelloAck{}, err
	}
	ackFrame, err := ReadFrame(conn)
	if err != nil {
		_ = conn.Close()
		return nil, HelloAck{}, fmt.Errorf("read asterlink hello ack: %w", err)
	}
	if ackFrame.Type != FrameHelloAck {
		_ = conn.Close()
		return nil, HelloAck{}, fmt.Errorf("expected FrameHelloAck, got 0x%02x", uint8(ackFrame.Type))
	}
	var ack HelloAck
	if err := json.Unmarshal(ackFrame.Payload, &ack); err != nil {
		_ = conn.Close()
		return nil, HelloAck{}, err
	}
	if !ack.Ok {
		_ = conn.Close()
		return nil, ack, fmt.Errorf("asterlink handshake rejected: %s", ack.Error)
	}
	_ = conn.SetDeadline(time.Time{})

	sess := newSession(ack.PeerID, hello, conn)
	sess.startReadLoop()
	return sess, ack, nil
}
