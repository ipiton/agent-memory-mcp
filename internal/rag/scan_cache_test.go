package rag

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeAged writes a file whose mtime is old enough to enter the scan cache.
func writeAged(t *testing.T, root, name, content string, age time.Duration) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-age).Truncate(time.Second)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func newScanCacheEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	srv := newBatchEmbeddingServer(t)
	t.Cleanup(srv.Close)
	root := newRootProject(t, "a.md", "b.md", "c.md")
	for _, name := range []string{"a", "b", "c"} {
		writeAged(t, root, "docs/"+name+".md", "# "+name+"\n\nfirst "+name, time.Hour)
	}
	engine := newRootEngine(t, root, t.TempDir(), srv.URL)
	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatal(err)
	}
	return engine, root
}

func indexedText(t *testing.T, engine *Engine, path string) string {
	t.Helper()
	chunks, err := engine.vecService.store.ChunksByDocPath(path)
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, chunk := range chunks {
		text.WriteString(chunk.Content)
	}
	return text.String()
}

func unreadPaths(scan documentScan) map[string]bool {
	unread := map[string]bool{}
	for _, doc := range scan.documents {
		if doc.unreadSource != "" {
			unread[doc.Path] = true
		}
	}
	return unread
}

func TestScanReadsOnlyChangedFiles(t *testing.T) {
	engine, root := newScanCacheEngine(t)
	if unread := unreadPaths(engine.docService.collectDocuments()); len(unread) != 3 {
		t.Fatalf("unchanged files were read again: skipped %v", unread)
	}
	if engine.needsIndexing() {
		t.Fatal("an unchanged corpus needs indexing")
	}

	writeAged(t, root, "docs/b.md", "# b\n\nsecond b", time.Minute)
	if !engine.needsIndexing() {
		t.Fatal("an edited file went unnoticed")
	}
	// The scan above already cached the edited file, so this run loads it from
	// a placeholder.
	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := indexedText(t, engine, "docs/b.md"); !strings.Contains(got, "second b") {
		t.Fatalf("edited file indexed as %q", got)
	}
	if got := indexedText(t, engine, "docs/a.md"); !strings.Contains(got, "first a") {
		t.Fatalf("untouched file indexed as %q", got)
	}

	if err := os.Remove(filepath.Join(root, "docs", "c.md")); err != nil {
		t.Fatal(err)
	}
	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := indexedText(t, engine, "docs/c.md"); got != "" {
		t.Fatalf("deleted file still indexed as %q", got)
	}
}

func TestScanCacheStillFeedsFullRebuild(t *testing.T) {
	engine, _ := newScanCacheEngine(t)
	if err := engine.vecService.store.SetMetadata("chunker_version", "older"); err != nil {
		t.Fatal(err)
	}
	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if got := indexedText(t, engine, "docs/"+name+".md"); !strings.Contains(got, "first "+name) {
			t.Fatalf("%s.md after rebuild = %q", name, got)
		}
	}
}

func TestScanCacheDoesNotHideMissingRecord(t *testing.T) {
	engine, _ := newScanCacheEngine(t)
	if err := engine.vecService.removeDocument("docs/a.md"); err != nil {
		t.Fatal(err)
	}
	if err := engine.vecService.store.SetMetadata(indexStateMetadataKey, indexStateDirty); err != nil {
		t.Fatal(err)
	}
	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := indexedText(t, engine, "docs/a.md"); !strings.Contains(got, "first a") {
		t.Fatalf("lost chunks were not restored: %q", got)
	}
}

func TestScanDoesNotCacheJustWrittenFile(t *testing.T) {
	engine, root := newScanCacheEngine(t)
	writeAged(t, root, "docs/a.md", "# a\n\nfresh a", 0)
	engine.docService.collectDocuments()
	if unreadPaths(engine.docService.collectDocuments())["docs/a.md"] {
		t.Fatal("a file written moments ago was trusted by mtime and size")
	}
}

func TestLostFileFailsBeforeAnythingIsDeleted(t *testing.T) {
	engine, root := newScanCacheEngine(t)
	scan := engine.docService.collectDocuments()
	if err := os.Remove(filepath.Join(root, "docs", "a.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.docService.readUnread(scan.documents); err == nil {
		t.Fatal("a file lost after the scan was ignored")
	}
}

func TestUnreadableCachedFileDoesNotStopIndexing(t *testing.T) {
	engine, root := newScanCacheEngine(t)
	// The first file of the scan, which used to be the only one probed.
	path := filepath.Join(root, "docs", "a.md")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("file permissions are not enforced here")
	}

	writeAged(t, root, "docs/b.md", "# b\n\nsecond b", time.Minute)
	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := indexedText(t, engine, "docs/b.md"); !strings.Contains(got, "second b") {
		t.Fatalf("edited file indexed as %q", got)
	}
	if got := indexedText(t, engine, "docs/a.md"); !strings.Contains(got, "first a") {
		t.Fatalf("unreadable file lost its chunks: %q", got)
	}
}
