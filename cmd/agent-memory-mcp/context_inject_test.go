package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipiton/agent-memory-mcp/internal/memory"
	"go.uber.org/zap"
)

func TestContextInjectHonorsSupersession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "memories.db")
	t.Setenv("MCP_DATA_PATH", dir)
	t.Setenv("MCP_MEMORY_DB_PATH", path)
	t.Setenv(envCompiling, "")
	store, err := memory.NewStore(path, nil, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	old := &memory.Memory{Type: memory.TypeSemantic, Context: "app", Content: "Route requests to blue"}
	next := &memory.Memory{Type: memory.TypeSemantic, Context: "app", Content: "Route requests to green"}
	for _, m := range []*memory.Memory{old, next} {
		if err := store.Store(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.MarkOutdated(ctx, old.ID, "cutover", next.ID); err != nil {
		t.Fatal(err)
	}

	check := func(want, reject string) {
		t.Helper()
		hits, err := store.Recall(ctx, "Route requests", memory.Filters{Context: "app"}, 10)
		if err != nil || len(hits) != 1 || hits[0].Memory.Content != want {
			t.Fatalf("unexpected recall: %v, %v", hits, err)
		}
		out := captureStdout(t, func() {
			if err := runContextInject([]string{"--context", "app"}); err != nil {
				t.Error(err)
			}
		})
		if !strings.Contains(out, want) || strings.Contains(out, reject) {
			t.Errorf("want %q only, got:\n%s", want, out)
		}
	}
	check(next.Content, old.Content)
	if _, err := store.Get(old.ID); err != nil {
		t.Fatalf("lost historical record: %v", err)
	}
	// A dangling link must not hide the only surviving record.
	if err := store.Delete(ctx, next.ID); err != nil {
		t.Fatal(err)
	}
	check(old.Content, next.Content)
}
