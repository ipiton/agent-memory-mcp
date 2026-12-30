package server

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/config"
	"github.com/ipiton/agent-memory-mcp/internal/memory"
	"github.com/ipiton/agent-memory-mcp/internal/userio"
)

//go:embed console.html
var consoleHTML string

type consoleQueryRequest struct {
	Mode       string   `json:"mode"`
	Query      string   `json:"query"`
	SourceType string   `json:"source_type"`
	MemoryType string   `json:"memory_type"`
	Context    string   `json:"context"`
	Service    string   `json:"service"`
	Tags       []string `json:"tags"`
	Limit      int      `json:"limit"`
	Debug      bool     `json:"debug"`
}

type consoleQueryResponse struct {
	Mode        string `json:"mode"`
	Query       string `json:"query"`
	Debug       bool   `json:"debug"`
	ResultCount int    `json:"result_count"`
	Results     any    `json:"results"`
}

func buildHTTPMux(server *MCPServer, cfg config.HTTPConfig) http.Handler {
	mux := http.NewServeMux()
	authToken := cfg.AuthToken

	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		// CORS: deny cross-origin by default
		w.Header().Set("Access-Control-Allow-Origin", "")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// MCP Streamable HTTP transport: clients (Cursor, etc.) open a GET
		// stream with Accept: text/event-stream for server-initiated messages.
		if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			if !authorizeHTTPRequest(w, r, authToken) {
				return
			}
			serveMCPSSE(w, r)
			return
		}

		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		if !authorizeHTTPRequest(w, r, authToken) {
			return
		}

		ct := r.Header.Get("Content-Type")
		if !strings.HasPrefix(ct, "application/json") {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)

		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			resp := errorResponse(nil, -32600, "Parse error", err.Error())
			writeJSON(w, http.StatusOK, resp)
			return
		}

		req.client = httpClientKey(w, r, req.Method)
		resp := server.handle(req)
		if resp == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if !authorizeHTTPRequest(w, r, authToken) {
			return
		}
		store := server.getMemoryStore()
		writeJSON(w, http.StatusOK, map[string]any{
			"status":           "ok",
			"rag_available":    server.hasRAGEngine(),
			"memory_available": store != nil,
			"memory_ready":     store != nil && store.CacheReady(),
		})
	})

	mux.HandleFunc("/console", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(consoleHTML))
	})

	mux.HandleFunc("/console/api/query", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorizeHTTPRequest(w, r, authToken) {
			return
		}
		ct := r.Header.Get("Content-Type")
		if !strings.HasPrefix(ct, "application/json") {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)

		var req consoleQueryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.Limit <= 0 {
			req.Limit = 10
		}
		if req.Limit > 50 {
			req.Limit = 50
		}

		filters := memory.Filters{Context: strings.TrimSpace(req.Context)}
		if memType := strings.TrimSpace(req.MemoryType); memType != "" && memType != "all" {
			parsedType, err := userio.ParseMemoryType(memType, "", true)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			filters.Type = parsedType
		}
		if len(req.Tags) > 0 {
			filters.Tags = userio.NormalizeTags(req.Tags)
		}

		switch strings.ToLower(strings.TrimSpace(req.Mode)) {
		case "", "documents", "document", "search":
			if !server.hasRAGEngine() {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "RAG engine not available"})
				return
			}
			if strings.TrimSpace(req.Query) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "query is required"})
				return
			}
			results, err := server.searchDocuments(r.Context(), req.Query, req.Limit, req.SourceType, req.Debug)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			if results == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "RAG engine not available"})
				return
			}
			writeJSON(w, http.StatusOK, consoleQueryResponse{
				Mode:        "documents",
				Query:       req.Query,
				Debug:       req.Debug,
				ResultCount: results.TotalFound,
				Results:     results,
			})
		case "memory", "memories":
			memoryStore := server.getMemoryStore()
			if memoryStore == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Memory store not available"})
				return
			}
			if strings.TrimSpace(req.Query) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "query is required"})
				return
			}
			results, err := memoryStore.Recall(r.Context(), req.Query, filters, req.Limit)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			results = filterMemorySearchResults(results, req.Service, req.Tags, req.Limit)
			writeJSON(w, http.StatusOK, consoleQueryResponse{
				Mode:        "memory",
				Query:       req.Query,
				Debug:       false,
				ResultCount: len(results),
				Results:     results,
			})
		case "canonical":
			memoryStore := server.getMemoryStore()
			if memoryStore == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Memory store not available"})
				return
			}
			if strings.TrimSpace(req.Query) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "query is required"})
				return
			}
			results, err := memoryStore.RecallCanonical(r.Context(), req.Query, filters, req.Limit)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			results = filterCanonicalSearchResults(results, req.Service, req.Tags, req.Limit)
			writeJSON(w, http.StatusOK, consoleQueryResponse{
				Mode:        "canonical",
				Query:       req.Query,
				Debug:       false,
				ResultCount: len(results),
				Results:     results,
			})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported mode"})
		}
	})

	return requireTrustedOrigin(server, cfg, mux)
}

// mcpSessionIDHeader is the MCP Streamable HTTP session header.
const mcpSessionIDHeader = "Mcp-Session-Id"

// httpClientKey tells HTTP clients apart for the session tracker (T187). One
// server process serves every HTTP client, so without a key their calls land
// in one session and the summary attributes one client's actions to another.
//
// initialize issues a fresh Mcp-Session-Id, as the Streamable HTTP spec
// describes; a client echoes it on every later request. The id is only a
// grouping key: an unknown id is not rejected, because Claude Code reconnects
// to a restarted server with its old id and no new initialize, and refusing it
// would break the client to protect a summary. A request with no usable id gets
// an empty key and is not tracked — a lost summary beats a merged one.
func httpClientKey(w http.ResponseWriter, r *http.Request, method string) string {
	if method == "initialize" {
		id := newMCPSessionID()
		if id == "" {
			return ""
		}
		w.Header().Set(mcpSessionIDHeader, id)
		return "http:" + id
	}
	id := r.Header.Get(mcpSessionIDHeader)
	if !validMCPSessionID(id) {
		return ""
	}
	return "http:" + id
}

func newMCPSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

// validMCPSessionID applies the spec's charset (visible ASCII 0x21–0x7E) and a
// length cap, so a header cannot grow the tracker's key space without bound.
func validMCPSessionID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7E {
			return false
		}
	}
	return true
}

// sseKeepAliveInterval is the cadence of keepalive comments on the GET /mcp
// SSE stream. Kept below the server IdleTimeout (120s) so the open connection
// is never reaped while idle.
const sseKeepAliveInterval = 25 * time.Second

// serveMCPSSE holds a Server-Sent Events stream open for the MCP Streamable
// HTTP transport. The server currently has no server-initiated messages to
// push, so the stream only emits keepalive comments until the client
// disconnects; this is enough to satisfy clients (Cursor) that require the
// GET channel to connect successfully.
func serveMCPSSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	rc := http.NewResponseController(w)
	// Long-lived stream: clear the write deadline so the server WriteTimeout
	// does not abort it mid-stream.
	_ = rc.SetWriteDeadline(time.Time{})

	if _, err := io.WriteString(w, ": stream open\n\n"); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}

	ticker := time.NewTicker(sseKeepAliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}

func authorizeHTTPRequest(w http.ResponseWriter, r *http.Request, authToken string) bool {
	if authToken == "" {
		return true
	}
	auth := r.Header.Get("Authorization")
	expected := "Bearer " + authToken
	if subtle.ConstantTimeCompare([]byte(auth), []byte(expected)) != 1 {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		// Connection likely closed; log at debug level would be ideal
		// but we only have the http.ResponseWriter here.
		_ = err
	}
}
