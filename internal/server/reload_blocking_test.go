package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/config"
	"github.com/ipiton/agent-memory-mcp/internal/paths"
)

// startBlockedIndexing returns a server whose index_documents call is stuck in
// the embedder until release is called.
func startBlockedIndexing(t *testing.T) (s *MCPServer, cfg config.Config, release func()) {
	t.Helper()
	started, gate := make(chan struct{}), make(chan struct{})
	var startOnce, releaseOnce sync.Once
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		startOnce.Do(func() { close(started) })
		<-gate
		http.Error(w, "stop", http.StatusInternalServerError)
	}))
	root, data := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("# A\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg = config.Config{
		RootPath: root, OutputMode: "line", LogPath: filepath.Join(data, "mcp.log"),
		RAG:        config.RAGConfig{Enabled: true, MaxResults: 10, IndexPath: filepath.Join(data, "index"), IndexDirs: []string{"a.md"}, ChunkSize: 2000},
		Embeddings: config.EmbeddingsConfig{OllamaBaseURL: ollama.URL, Dimension: 2, Mode: "local-only"},
	}
	guard, err := paths.NewGuard(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s = New(cfg, guard)
	indexed := make(chan struct{})
	go func() {
		defer close(indexed)
		_, _ = s.handleToolsCall(json.RawMessage(`{"name":"index_documents","arguments":{}}`), "")
	}()
	release = func() { releaseOnce.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		release()
		<-indexed
		s.Shutdown()
		ollama.Close()
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("indexing did not reach the embedder")
	}
	return s, cfg, release
}

func finishes(f func()) bool {
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

func TestReloadDuringIndexingDoesNotBlockOtherTools(t *testing.T) {
	s, cfg, _ := startBlockedIndexing(t)
	cfg.RAG.Enabled = false
	go s.ReloadConfig(cfg)
	time.Sleep(100 * time.Millisecond) // let the reload queue for the lock
	if !finishes(func() {
		_, _ = s.handleToolsCall(json.RawMessage(`{"name":"repo_list","arguments":{}}`), "")
	}) {
		t.Fatal("repo_list is blocked until indexing finishes")
	}
}

func TestShutdownDoesNotWaitForFullIndexing(t *testing.T) {
	s, _, _ := startBlockedIndexing(t)
	if !finishes(s.Shutdown) {
		t.Fatal("Shutdown is blocked until indexing finishes")
	}
}
