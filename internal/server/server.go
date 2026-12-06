// Package server speaks MCP over Streamable HTTP and authenticates callers.
package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/runepost/makemcp/internal/gateway"
)

const (
	maxBody        = 1 << 20
	elicitTimeout  = 2 * time.Minute
	sessionIdleTTL = time.Hour
	maxSessions    = 256
	headerSession  = "Mcp-Session-Id"
)

// Supported protocol versions, newest first.
var protocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// Config configures a Server.
type Config struct {
	Gateway      *gateway.Gateway
	Token        string // empty disables authentication
	AllowOrigins []string
	Version      string
	Logger       *slog.Logger
}

// Server is the HTTP handler for /mcp.
type Server struct {
	gw      *gateway.Gateway
	log     *slog.Logger
	version string

	hasToken    bool
	tokenDigest [32]byte
	caller      string
	origins     map[string]bool

	mu       sync.Mutex
	sessions map[string]*session
	nextID   atomic.Uint64

	closing   chan struct{} // closed by CloseStreams
	closeOnce sync.Once
}

// New builds a Server.
func New(cfg Config) *Server {
	s := &Server{
		gw:       cfg.Gateway,
		log:      cfg.Logger,
		version:  cfg.Version,
		origins:  map[string]bool{},
		sessions: map[string]*session{},
		caller:   "anonymous",
		closing:  make(chan struct{}),
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if cfg.Token != "" {
		s.hasToken = true
		s.tokenDigest = sha256.Sum256([]byte(cfg.Token))
		s.caller = hex.EncodeToString(s.tokenDigest[:])[:8]
	}
	for _, o := range cfg.AllowOrigins {
		s.origins[normalizeOrigin(o)] = true
	}
	return s
}

func normalizeOrigin(o string) string { return strings.ToLower(strings.TrimRight(o, "/")) }

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.handleMCP)
	return mux
}

// CloseStreams ends every open notification stream and abandons pending
// confirmations, so http.Server.Shutdown does not wait on them. Register it
// with http.Server.RegisterOnShutdown.
func (s *Server) CloseStreams() {
	s.closeOnce.Do(func() { close(s.closing) })
}

// NotifyToolsChanged tells connected clients to re-list tools.
func (s *Server) NotifyToolsChanged() {
	msg := []byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		select {
		case sess.events <- msg:
		default:
		}
	}
}

func (s *Server) authorized(r *http.Request) bool {
	if !s.hasToken {
		return true
	}
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return false
	}
	got := sha256.Sum256([]byte(h[len(prefix):]))
	return subtle.ConstantTimeCompare(got[:], s.tokenDigest[:]) == 1
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !s.origins[normalizeOrigin(o)] {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPost:
		s.handlePost(w, r)
	case http.MethodGet:
		s.handleStream(w, r)
	case http.MethodDelete:
		if sess := s.lookup(r.Header.Get(headerSession)); sess != nil {
			s.drop(sess.id)
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// JSON-RPC types.

type rpcMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

const (
	errParse          = -32700
	errInvalidRequest = -32600
	errMethodNotFound = -32601
	errInvalidParams  = -32602
)

func respond(id json.RawMessage, result any) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func respondErr(id json.RawMessage, code int, msg string) rpcResponse {
	if id == nil {
		id = json.RawMessage("null")
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, respondErr(nil, errInvalidRequest, "request body too large"))
		return
	}
	if t := bytes.TrimSpace(body); len(t) > 0 && t[0] == '[' {
		writeJSON(w, http.StatusBadRequest, respondErr(nil, errInvalidRequest, "JSON-RPC batches are not supported"))
		return
	}
	var msg rpcMsg
	if err := json.Unmarshal(body, &msg); err != nil {
		writeJSON(w, http.StatusBadRequest, respondErr(nil, errParse, "parse error"))
		return
	}

	var sess *session
	if msg.Method == "initialize" && msg.ID != nil {
		s.initialize(w, msg)
		return
	}
	sess = s.lookup(r.Header.Get(headerSession))
	if sess == nil {
		if r.Header.Get(headerSession) == "" {
			http.Error(w, "missing Mcp-Session-Id header", http.StatusBadRequest)
		} else {
			http.Error(w, "unknown session; initialize again", http.StatusNotFound)
		}
		return
	}

	switch {
	case msg.Method == "": // a response to a server-initiated request
		if msg.ID != nil {
			if id, ok := idString(msg.ID); ok {
				sess.deliver(id, msg)
			}
		}
		w.WriteHeader(http.StatusAccepted)
	case msg.ID == nil: // notification
		w.WriteHeader(http.StatusAccepted)
	default:
		s.dispatch(w, r, sess, msg)
	}
}

func (s *Server) dispatch(w http.ResponseWriter, r *http.Request, sess *session, msg rpcMsg) {
	switch msg.Method {
	case "ping":
		writeJSON(w, http.StatusOK, respond(msg.ID, map[string]any{}))
	case "tools/list":
		tools := []any{}
		for _, t := range s.gw.Tools() {
			tools = append(tools, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"inputSchema": t.Schema,
				"annotations": t.Annotations,
			})
		}
		writeJSON(w, http.StatusOK, respond(msg.ID, map[string]any{"tools": tools}))
	case "tools/call":
		s.toolsCall(w, r, sess, msg)
	default:
		writeJSON(w, http.StatusOK, respondErr(msg.ID, errMethodNotFound, "method not found: "+msg.Method))
	}
}

func (s *Server) initialize(w http.ResponseWriter, msg rpcMsg) {
	var p struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
	}
	_ = json.Unmarshal(msg.Params, &p)

	version := protocolVersions[0]
	for _, v := range protocolVersions {
		if v == p.ProtocolVersion {
			version = v
		}
	}
	_, hasElicit := p.Capabilities["elicitation"]
	sess := s.newSession(hasElicit && version >= "2025-06-18")

	w.Header().Set(headerSession, sess.id)
	writeJSON(w, http.StatusOK, respond(msg.ID, map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
		"serverInfo":      map[string]any{"name": "makemcp", "version": s.version},
	}))
}

func (s *Server) toolsCall(w http.ResponseWriter, r *http.Request, sess *session, msg rpcMsg) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := decodeNumbers(msg.Params, &p); err != nil || p.Name == "" {
		writeJSON(w, http.StatusOK, respondErr(msg.ID, errInvalidParams, "invalid params: tools/call needs a name"))
		return
	}
	args := map[string]any{}
	if a := bytes.TrimSpace(p.Arguments); len(a) > 0 && string(a) != "null" {
		if err := decodeNumbers(a, &args); err != nil {
			writeJSON(w, http.StatusOK, respondErr(msg.ID, errInvalidParams, "invalid params: arguments must be an object"))
			return
		}
	}

	out := &output{w: w}
	confirm := func(ctx context.Context, message string) (bool, error) {
		return s.elicit(ctx, sess, out, message)
	}
	res, err := s.gw.Call(r.Context(), s.caller, p.Name, args, confirm)

	switch {
	case errors.Is(err, gateway.ErrUnknownTool):
		out.send(respondErr(msg.ID, errInvalidParams, err.Error()))
	case err != nil:
		out.send(respond(msg.ID, toolResult(err.Error(), true)))
	default:
		text, _ := json.Marshal(res)
		out.send(respond(msg.ID, toolResult(string(text), res.ExitCode != 0 || res.TimedOut)))
	}
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": isError,
	}
}

// elicit asks the human, through the client, to confirm a destructive call.
func (s *Server) elicit(ctx context.Context, sess *session, out *output, message string) (bool, error) {
	if !sess.elicit {
		return false, gateway.ErrNoConfirm
	}
	id := fmt.Sprintf("makemcp-%d", s.nextID.Add(1))
	ch := sess.expect(id)
	defer sess.forget(id)

	req, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "elicitation/create",
		"params": map[string]any{
			"message": message,
			"requestedSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	})
	if err := out.stream(req); err != nil {
		return false, err
	}

	select {
	case reply := <-ch:
		if reply.Error != nil {
			return false, errors.New(reply.Error.Message)
		}
		var res struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(reply.Result, &res); err != nil {
			return false, err
		}
		return res.Action == "accept", nil
	case <-s.closing:
		return false, errors.New("server is shutting down")
	case <-time.After(elicitTimeout):
		return false, errors.New("timed out waiting for the human")
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// output writes a call's single response, as plain JSON or, once a server
// request has been sent, as a server-sent-event stream.
type output struct {
	w       http.ResponseWriter
	started bool
}

func (o *output) stream(payload []byte) error {
	if !o.started {
		h := o.w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		o.w.WriteHeader(http.StatusOK)
		o.started = true
	}
	return writeEvent(o.w, payload)
}

func (o *output) send(resp rpcResponse) {
	if o.started {
		b, _ := json.Marshal(resp)
		_ = writeEvent(o.w, b)
		return
	}
	writeJSON(o.w, http.StatusOK, resp)
}

func writeEvent(w http.ResponseWriter, payload []byte) error {
	if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// idString decodes a JSON-RPC id that the server issued as a string. Decoding,
// rather than comparing raw bytes, accepts any valid JSON encoding of it.
func idString(raw json.RawMessage) (string, bool) {
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return "", false
	}
	return id, true
}

// decodeNumbers decodes JSON keeping integers exact.
func decodeNumbers(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(v)
}

// handleStream serves the optional GET stream used for server notifications.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	sess := s.lookup(r.Header.Get(headerSession))
	if sess == nil {
		http.Error(w, "missing or unknown session", http.StatusBadRequest)
		return
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "Accept must include text/event-stream", http.StatusNotAcceptable)
		return
	}
	if !sess.streaming.CompareAndSwap(false, true) {
		http.Error(w, "a stream is already open for this session", http.StatusConflict)
		return
	}
	defer sess.streaming.Store(false)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()

	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case ev := <-sess.events:
			if writeEvent(w, ev) != nil {
				return
			}
		case <-tick.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			_ = rc.Flush()
		case <-s.closing:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// Sessions.

type session struct {
	id        string
	elicit    bool
	events    chan []byte
	streaming atomic.Bool

	mu      sync.Mutex
	last    time.Time
	pending map[string]chan rpcMsg
}

func (s *session) expect(key string) chan rpcMsg {
	ch := make(chan rpcMsg, 1)
	s.mu.Lock()
	s.pending[key] = ch
	s.mu.Unlock()
	return ch
}

func (s *session) forget(key string) {
	s.mu.Lock()
	delete(s.pending, key)
	s.mu.Unlock()
}

func (s *session) deliver(key string, m rpcMsg) {
	s.mu.Lock()
	ch := s.pending[key]
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- m:
		default:
		}
	}
}

func (s *Server) newSession(elicit bool) *session {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	sess := &session{
		id:      hex.EncodeToString(b),
		elicit:  elicit,
		events:  make(chan []byte, 8),
		pending: map[string]chan rpcMsg{},
		last:    time.Now(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, o := range s.sessions {
		o.mu.Lock()
		idle := now.Sub(o.last)
		o.mu.Unlock()
		if idle > sessionIdleTTL {
			delete(s.sessions, id)
		}
	}
	for len(s.sessions) >= maxSessions {
		var oldest string
		var oldestT time.Time
		for id, o := range s.sessions {
			o.mu.Lock()
			t := o.last
			o.mu.Unlock()
			if oldest == "" || t.Before(oldestT) {
				oldest, oldestT = id, t
			}
		}
		delete(s.sessions, oldest)
	}
	s.sessions[sess.id] = sess
	return sess
}

func (s *Server) lookup(id string) *session {
	if id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	if sess != nil {
		sess.mu.Lock()
		sess.last = time.Now()
		sess.mu.Unlock()
	}
	return sess
}

func (s *Server) drop(id string) {
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}
