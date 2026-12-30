// Package server implements the MCP protocol server with stdio and HTTP transports.
package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/config"
	"github.com/ipiton/agent-memory-mcp/internal/embedder"
	"github.com/ipiton/agent-memory-mcp/internal/logger"
	"github.com/ipiton/agent-memory-mcp/internal/memory"
	"github.com/ipiton/agent-memory-mcp/internal/paths"
	"github.com/ipiton/agent-memory-mcp/internal/rag"
	"github.com/ipiton/agent-memory-mcp/internal/stats"
	"github.com/ipiton/agent-memory-mcp/internal/steward"
	"go.uber.org/zap"
)

const maxRequestBodyBytes = 10 * 1024 * 1024 // 10 MB

const protocolVersion = "2025-11-25"

// Version is set via ldflags at build time: -ldflags "-X ...server.Version=..."
// Falls back to "dev" if not set.
var Version = "dev"

// JSON-RPC structures

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`

	// client is the transport-level key the session tracker groups calls by
	// (T187): stdioClientKey for the stdio process, "http:<Mcp-Session-Id>"
	// over HTTP, empty when the caller cannot be told apart from others —
	// such calls are not tracked.
	client string
}

// stdioClientKey is the only client of a stdio server: the process is the session.
const stdioClientKey = "stdio"

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// MCPServer implements the MCP protocol server with RAG and memory capabilities.
type MCPServer struct {
	configMu          sync.RWMutex // independent of long-running RAG operations
	config            config.Config
	pathGuard         *paths.Guard
	indexPathGuard    *paths.Guard // guarded by ragMu; configured index root
	stats             *stats.Logger
	ragEngine         *rag.Engine
	ragMu             sync.RWMutex // held for the lifetime of each RAG operation
	shutdownOnce      sync.Once
	closed            bool       // guarded by reloadMu
	reloadMu          sync.Mutex // serializes full config reloads (watcher vs SIGHUP), M15
	memoryStore       *memory.Store
	embedder          embedder.Service
	fileLogger        *logger.FileLogger
	sessionTracker    *sessionTracker
	stewardService    *steward.Service
	stewardScheduler  *steward.Scheduler
	sedimentScheduler *sedimentScheduler
	archiveScheduler  *archiveSweepScheduler
	toolHandlers      map[string]toolHandler
}

// New creates a new MCPServer with the given configuration and path guard.
// Subsystem construction is decomposed into init* helpers in bootstrap.go
// (Round 3 H17); New orchestrates them in order.
func New(cfg config.Config, guard *paths.Guard) *MCPServer {
	fileLogger := initFileLogger(cfg)
	applyMemoryLimit(cfg, fileLogger)
	ragEngine := initRAGEngine(cfg, fileLogger)
	memoryStore, emb := initMemoryStore(cfg, fileLogger)

	fileLogger.Info("MCP server initialized",
		zap.Bool("rag_available", ragEngine != nil),
		zap.Bool("memory_available", memoryStore != nil),
	)

	stewardSvc, stewardSched := initStewardService(cfg, memoryStore, fileLogger)

	srv := &MCPServer{
		config:            cfg,
		pathGuard:         guard,
		indexPathGuard:    newIndexPathGuard(cfg.RAG.IndexRoot, guard),
		stats:             stats.NewLogger(cfg),
		ragEngine:         ragEngine,
		memoryStore:       memoryStore,
		embedder:          embedder.AsService(emb),
		fileLogger:        fileLogger,
		sessionTracker:    newSessionTracker(cfg, memoryStore, fileLogger),
		stewardService:    stewardSvc,
		stewardScheduler:  stewardSched,
		sedimentScheduler: newSedimentScheduler(memoryStore, fileLogger, cfg.Sediment.Enabled, cfg.Sediment.ScheduleInterval),
	}
	// Start the sediment background loop now so it runs regardless of
	// transport (stdio or HTTP). newSedimentScheduler returns nil when
	// the feature flag is off or the interval is zero, so Start() is a
	// no-op in that case.
	srv.sedimentScheduler.Start()
	// Start the zero-ops archive-sweep loop (T63). newArchiveSweepScheduler
	// returns nil when disabled or no memory store, so Start() no-ops then.
	srv.archiveScheduler = newArchiveSweepScheduler(srv, cfg.Lifecycle.ArchiveSweepEnabled, cfg.Lifecycle.ArchiveSweepInterval)
	srv.archiveScheduler.Start()
	// Wire session close event to steward scheduler.
	if srv.sessionTracker != nil && stewardSched != nil {
		srv.sessionTracker.onSessionClose = func() {
			stewardSched.TriggerEvent("session_close")
		}
	}

	srv.toolHandlers = srv.buildToolHandlers()
	return srv
}

// RunStdio runs the server in stdio mode, reading JSON-RPC requests from stdin.
// It returns when stdin closes or ctx is cancelled, whichever comes first. A
// read on stdin cannot be interrupted, so the loop runs in its own goroutine
// and is abandoned on cancellation: the caller is about to exit anyway, and
// waiting for it would keep a client's SIGTERM from reaching Shutdown (T172).
func RunStdio(ctx context.Context, start *StdioStart) error {
	done := make(chan error, 1)
	go func() { done <- serveStdio(start, os.Stdin, os.Stdout) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}

func serveStdio(start *StdioStart, in io.Reader, out io.Writer) error {
	reader := bufio.NewReader(in)
	writer := bufio.NewWriter(out)
	outputMode := start.cfg.OutputMode

	for {
		payload, mode, err := readMessage(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if outputMode == "" && mode != "" {
			outputMode = mode
		}
		if len(strings.TrimSpace(string(payload))) == 0 {
			continue
		}

		var req rpcRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			resp := errorResponse(nil, -32600, "invalid request", err.Error())
			if err := writeResponse(writer, resp, outputMode); err != nil {
				return err
			}
			continue
		}

		req.client = stdioClientKey
		resp := start.handle(req)
		if resp == nil {
			continue
		}
		if err := writeResponse(writer, resp, outputMode); err != nil {
			return err
		}
	}
}

// HTTPListener is the port of a server that may still be starting. Opening the
// indexes and loading the memory cache took 11 minutes on a machine out of memory,
// and a closed port for that long cannot be told from a dead service.
type HTTPListener struct {
	// Keep the policy validated for this bind even if a reload races startup.
	cfg      config.HTTPConfig
	listener net.Listener
	server   *http.Server
	handler  atomic.Pointer[http.Handler]
	errCh    chan error
}

// ListenHTTP binds the port and answers 503 until RunHTTP takes over. A port that
// is taken now fails before the start-up work rather than after it.
func ListenHTTP(cfg config.Config) (*HTTPListener, error) {
	if err := validateHTTPExposure(cfg); err != nil {
		return nil, err
	}
	addr := httpListenAddr(cfg)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("http server failed: %w", err)
	}

	l := &HTTPListener{cfg: cfg.HTTP, listener: listener, errCh: make(chan error, 1)}
	var starting http.Handler = http.HandlerFunc(serveStarting)
	l.handler.Store(&starting)
	l.server = &http.Server{
		Addr: addr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			(*l.handler.Load()).ServeHTTP(w, r)
		}),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}
	go func() {
		if err := l.server.Serve(listener); err != nil && err != http.ErrServerClosed {
			l.errCh <- err
		}
		close(l.errCh)
	}()
	return l, nil
}

func serveStarting(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Retry-After", "5")
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "starting"})
}

// RunHTTP serves server on the listener, blocking until ctx is cancelled
// and then gracefully shutting down.
func RunHTTP(ctx context.Context, server *MCPServer, l *HTTPListener) error {
	var mux http.Handler = buildHTTPMux(server, l.cfg)
	logHTTPExposurePolicy(server, l.cfg)

	server.fileLogger.Info("Starting HTTP server",
		zap.String("address", l.server.Addr),
		zap.String("mode", l.cfg.Mode),
	)
	l.handler.Store(&mux)

	select {
	case err := <-l.errCh:
		return fmt.Errorf("http server failed: %w", err)
	case <-ctx.Done():
		// Cancel indexing before HTTP shutdown waits for active handlers.
		server.beginShutdown()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := l.server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("http server shutdown failed: %w", err)
		}
		return nil
	}
}

func (s *MCPServer) handle(req rpcRequest) *rpcResponse {
	if isNotification(req.ID) {
		s.handleNotification(req)
		return nil
	}

	result, rpcErr := s.dispatch(req)
	if rpcErr != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   rpcErr,
		}
	}

	return &rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
	}
}

func (s *MCPServer) handleNotification(req rpcRequest) {
	// Notifications (e.g. "initialized") require no response.
	if s.sessionTracker != nil {
		s.sessionTracker.HandleNotification(req.client, req.Method, req.Params)
	}
}

func (s *MCPServer) dispatch(req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return s.handleInitialize(req.client, req.Params)
	case "resources/list":
		return s.handleResourcesList(req.Params)
	case "resources/read":
		return s.handleResourcesRead(req.Params)
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "tools/list":
		return s.handleToolsList(req.Params)
	case "tools/call":
		return s.handleToolsCall(req.Params, req.client)
	default:
		s.logUnknownMethod(req)
		return nil, &rpcError{Code: rpcErrMethodNotFound, Message: "method not found"}
	}
}

// requestMeta is the subset of a request's `_meta` we inspect. Under revision
// 2026-07-28 clients carry their protocol version on every request; under the
// revision we implement (2025-11-25) the field is simply absent.
type requestMeta struct {
	Meta struct {
		ProtocolVersion string `json:"io.modelcontextprotocol/protocolVersion"`
	} `json:"_meta"`
}

// logUnknownMethod records calls to methods we do not implement.
//
// This is the migration tripwire for MCP-PROTOCOL-MIGRATION-2026-07-28, and it
// exists because the obvious place to watch — initialize — turned out to be
// blind. Measured 2026-08-10 against a live client: Claude Code reconnects to a
// restarted HTTP server by going straight to tools/call and never re-sends
// initialize, which our dispatch accepts because no handshake is required. A
// detector on initialize therefore never fires for the case it was built for.
//
// An unknown method is the reliable signal instead: a client that has moved to
// 2026-07-28 calls server/discover, a mandatory RPC we do not implement, and
// today that returns method-not-found silently. The protocol version is read
// from _meta when present, so the line says which revision the caller speaks
// rather than only that something unknown was asked for.
func (s *MCPServer) logUnknownMethod(req rpcRequest) {
	if s.fileLogger == nil {
		return
	}

	var m requestMeta
	if len(req.Params) > 0 {
		// A parse failure is not worth reporting separately: the method is
		// unknown either way, and that is the fact we are recording.
		_ = json.Unmarshal(req.Params, &m)
	}

	s.fileLogger.Warn("unknown method",
		zap.String("method", req.Method),
		zap.String("client_protocol_version", m.Meta.ProtocolVersion),
		zap.String("server_protocol_version", protocolVersion),
	)
}

// initializeParams is the subset of the client's initialize request we inspect.
// Everything outside these fields is deliberately ignored.
type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
	ClientInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"clientInfo"`
}

// logClientProtocolVersion records which protocol revision the client asked for.
//
// The server does not negotiate: handleInitialize always answers with its own
// protocolVersion regardless of the request. Without this log line a divergence
// between client and server is unobservable, so we would learn that the client
// moved to a newer revision from a failure rather than from telemetry. Logging
// only — the response is unchanged, and a mismatch is not an error here.
func (s *MCPServer) logClientProtocolVersion(params json.RawMessage) {
	if s.fileLogger == nil {
		return
	}

	var p initializeParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			s.fileLogger.Warn("initialize: failed to parse params",
				zap.String("server_protocol_version", protocolVersion),
				zap.Error(err),
			)
			return
		}
	}

	s.fileLogger.Info("initialize: client protocol version",
		zap.String("client_protocol_version", p.ProtocolVersion),
		zap.String("server_protocol_version", protocolVersion),
		zap.Bool("protocol_version_match", p.ProtocolVersion == protocolVersion),
		zap.String("client_name", p.ClientInfo.Name),
		zap.String("client_version", p.ClientInfo.Version),
	)
}

func (s *MCPServer) handleInitialize(client string, params json.RawMessage) (any, *rpcError) {
	s.logClientProtocolVersion(params)
	if s.sessionTracker != nil {
		var p initializeParams
		if json.Unmarshal(params, &p) == nil {
			s.sessionTracker.SetClientName(client, p.ClientInfo.Name)
		}
	}

	return initializeResult(), nil
}

func initializeResult() map[string]any {
	return map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities": map[string]any{
			"resources": map[string]any{
				"listChanged": false,
			},
			"tools": map[string]any{
				"listChanged": false,
			},
		},
		"serverInfo": map[string]any{
			"name":    "agent-memory-mcp",
			"version": Version,
		},
	}
}

// hasRAGEngine checks availability without exposing an engine that can be retired.
func (s *MCPServer) hasRAGEngine() bool {
	s.ragMu.RLock()
	defer s.ragMu.RUnlock()
	return s.ragEngine != nil
}

// Config readers must not queue behind a reload draining the old engine.
func (s *MCPServer) configSnapshot() config.Config {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	return s.config
}

// getMemoryStore returns the memory store. memoryStore is set once during
// New() and never reassigned afterwards (no ReloadMemory equivalent), so
// no lock is needed. Keep one access point in case this changes.
func (s *MCPServer) getMemoryStore() *memory.Store {
	return s.memoryStore
}

// ReloadFromFile re-reads the config file and applies it as one atomic unit,
// serialized against every other reload trigger via reloadMu. Without this the
// config watcher and the SIGHUP handler could interleave their load+apply
// sequences and let a slower reload clobber a newer config (Round 3 M15).
func (s *MCPServer) ReloadFromFile(path string) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	newCfg, err := config.LoadFromFile(path)
	if err != nil {
		return err
	}
	s.reloadConfigLocked(newCfg)
	return nil
}

// ApplyReload applies an already-loaded config under the same reload barrier as
// ReloadFromFile, so the watcher (which loads for change-detection) and the
// SIGHUP handler never run a reload concurrently (Round 3 M15).
func (s *MCPServer) ApplyReload(newCfg config.Config) {
	s.ReloadConfig(newCfg)
}

// ReloadConfig swaps the effective config even if the new engine cannot start.
func (s *MCPServer) ReloadConfig(newCfg config.Config) {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	s.reloadConfigLocked(newCfg)
}

// All engine replacements hold reloadMu. Signal the outgoing engine before
// waiting for ragMu: an indexing call can hold a read lock while blocked on I/O.
func (s *MCPServer) lockForRAGChange() {
	if s.ragEngine != nil {
		s.ragEngine.BeginStop()
	}
	s.ragMu.Lock()
}

func (s *MCPServer) reloadConfigLocked(newCfg config.Config) {
	s.lockForRAGChange()
	defer s.ragMu.Unlock()

	if s.closed {
		return
	}

	// T91 L12: name what the reload cannot apply. The scope is deliberately
	// narrow (see reloadAppliedNote), but an operator who edits config.env and
	// reads "config reloaded" has no way to tell that their new session timeout
	// or sweep interval is still the old one.
	if restart := restartRequiredChanges(s.config, newCfg); len(restart) > 0 && s.fileLogger != nil {
		s.fileLogger.Warn("Config reload: some changes require a restart to take effect",
			zap.Strings("requires_restart", restart),
			zap.String("applied_by_reload", reloadAppliedNote),
		)
	}

	if newCfg.RAG.IndexRoot != s.config.RAG.IndexRoot {
		s.indexPathGuard = newIndexPathGuard(newCfg.RAG.IndexRoot, s.pathGuard)
	}
	// RAG readers also hold ragMu so the root and engine change together.
	s.configMu.Lock()
	s.config = newCfg
	s.configMu.Unlock()

	if s.ragEngine != nil {
		s.ragEngine.Stop()
		s.ragEngine = nil
	}

	if !newCfg.RAG.Enabled {
		s.fileLogger.Info("Config reload: RAG disabled")
		return
	}

	engine := rag.NewEngine(newCfg, s.fileLogger)
	if engine == nil {
		s.fileLogger.Warn("Config reload: RAG engine initialization failed")
		return
	}

	s.ragEngine = engine
	s.fileLogger.Info("Config reload: RAG engine restarted",
		zap.String("root_path", newCfg.RootPath),
		zap.Bool("rag_enabled", newCfg.RAG.Enabled),
		zap.Strings("index_dirs", newCfg.RAG.IndexDirs),
	)
}

// ReloadRAG is the legacy entry point kept for any external callers. New code
// should use ReloadConfig.
//
// Deprecated: use ReloadConfig.
func (s *MCPServer) ReloadRAG(newCfg config.Config) { s.ReloadConfig(newCfg) }

// Shutdown gracefully shuts down the server, closing all resources.
func (s *MCPServer) Shutdown() {
	s.shutdownOnce.Do(s.shutdown)
}

func (s *MCPServer) beginShutdown() {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	s.closed = true
	if s.ragEngine != nil {
		s.ragEngine.BeginStop()
	}
}

func (s *MCPServer) shutdown() {
	s.beginShutdown()
	if s.stewardScheduler != nil {
		s.stewardScheduler.Stop()
	}
	if s.sedimentScheduler != nil {
		s.sedimentScheduler.Close()
	}
	if s.archiveScheduler != nil {
		s.archiveScheduler.Close()
	}
	if s.sessionTracker != nil {
		s.sessionTracker.Close()
	}
	s.reloadMu.Lock()
	s.ragMu.Lock()
	if s.ragEngine != nil {
		s.ragEngine.Stop()
		s.ragEngine = nil
	}
	s.ragMu.Unlock()
	s.reloadMu.Unlock()
	if s.memoryStore != nil {
		if err := s.memoryStore.Close(); err != nil && s.fileLogger != nil {
			s.fileLogger.Warn("Failed to close memory store", zap.Error(err))
		}
	}
	if s.embedder != nil {
		s.embedder.Close()
	}
	if err := s.fileLogger.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to close file logger: %v\n", err)
	}
}

func isNotification(id json.RawMessage) bool {
	if len(id) == 0 {
		return true
	}
	if string(id) == "null" {
		return true
	}
	return false
}

func errorResponse(id json.RawMessage, code int, message string, data any) *rpcResponse {
	return &rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &rpcError{
			Code:    code,
			Message: message,
			Data:    data,
		},
	}
}

func readMessage(r *bufio.Reader) ([]byte, string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, "", err
	}
	line = strings.TrimSpace(line)
	for line == "" {
		line, err = r.ReadString('\n')
		if err != nil {
			return nil, "", err
		}
		line = strings.TrimSpace(line)
	}

	if strings.HasPrefix(line, "{") {
		return []byte(line), "line", nil
	}

	contentLength := 0
	for {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "content-length:") {
			_, err := fmt.Sscanf(lower, "content-length: %d", &contentLength)
			if err != nil {
				return nil, "content-length", fmt.Errorf("invalid content-length header: %w", err)
			}
		}
		line, err = r.ReadString('\n')
		if err != nil {
			return nil, "content-length", err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
	}
	if contentLength <= 0 {
		return nil, "content-length", fmt.Errorf("missing content-length header")
	}
	if int64(contentLength) > maxRequestBodyBytes {
		return nil, "content-length", fmt.Errorf("request too large: %d bytes (max %d)", contentLength, maxRequestBodyBytes)
	}
	payload := make([]byte, contentLength)
	_, err = io.ReadFull(r, payload)
	if err != nil {
		return nil, "content-length", err
	}
	return payload, "content-length", nil
}

func writeResponse(w *bufio.Writer, resp *rpcResponse, mode string) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if mode == "line" {
		if _, err := w.Write(payload); err != nil {
			return err
		}
		if _, err := w.WriteString("\n"); err != nil {
			return err
		}
		return w.Flush()
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	if _, err := w.WriteString(header); err != nil {
		return err
	}
	if _, err := w.Write(payload); err != nil {
		return err
	}
	return w.Flush()
}
