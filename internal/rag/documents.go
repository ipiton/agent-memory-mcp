package rag

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/paths"
	"github.com/ipiton/agent-memory-mcp/internal/secrets"
	"go.uber.org/zap"
)

type documentService struct {
	config docServiceConfig
	logger *zap.Logger

	seenMu sync.Mutex
	seen   map[string]seenFile // by absolute path; replaced whole by each scan
}

// seenFile is what the last scan learned about a file (T199). It lives only in
// memory: a restart or a config reload starts with a full scan, so new redaction
// or chunking rules still reach every file.
type seenFile struct {
	modTime time.Time
	size    int64
	hash    string
	path    string
	chunks  int
}

// seenSettleTime keeps a just-written file out of the cache: on a filesystem
// with coarse timestamps a second write can leave mtime and size unchanged.
const seenSettleTime = 2 * time.Second

// defaultIndexExcludeDirs uses the shared exclude list from paths package.
var defaultIndexExcludeDirs = paths.DefaultExcludeDirs

func calculateFileHash(content string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:])
}

func newDocumentService(cfg docServiceConfig, logger *zap.Logger) *documentService {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &documentService{config: cfg, logger: logger}
}

type documentScan struct {
	repoRoot string
	// documents holds the chunks of new and changed files and one placeholder
	// (unreadSource set) per unchanged file. total counts chunks of both.
	documents        []document
	total            int
	unavailablePaths []string
}

func (scan documentScan) isUnavailable(path string) bool {
	target := filepath.Join(scan.repoRoot, filepath.FromSlash(path))
	for _, prefix := range scan.unavailablePaths {
		base := filepath.Join(scan.repoRoot, filepath.FromSlash(prefix))
		relative, err := filepath.Rel(base, target)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (ds *documentService) collectDocuments() documentScan {
	scan := documentScan{repoRoot: ds.config.RepoRoot}
	unavailable := func(path string, err error) {
		scan.unavailablePaths = append(scan.unavailablePaths, ds.relPath(path))
		ds.logger.Warn("Index source unavailable", zap.String("path", path), zap.Error(err))
	}
	// A file that yields no documents is invisible otherwise, and a silently
	// empty index reads exactly like a correctly empty one.
	var considered, empty, unchanged, total int

	ds.seenMu.Lock()
	previous := ds.seen
	ds.seenMu.Unlock()
	seen := make(map[string]seenFile, len(previous))
	collect := func(path string) error {
		considered++
		// Stat before the read: a write in between leaves an old mtime in the
		// cache, and the next scan reads the file again.
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if known, ok := previous[path]; ok && known.size == info.Size() && known.modTime.Equal(info.ModTime()) {
			seen[path] = known
			unchanged++
			total += known.chunks
			if known.chunks == 0 {
				empty++
				return nil
			}
			scan.documents = append(scan.documents, document{
				Path: known.path, FileHash: known.hash, LastModified: known.modTime, unreadSource: path,
			})
			return nil
		}
		docs, err := ds.processFile(path, info.ModTime())
		if err != nil {
			return err
		}
		if len(docs) == 0 {
			empty++
		}
		if time.Since(info.ModTime()) > seenSettleTime {
			entry := seenFile{modTime: info.ModTime(), size: info.Size(), chunks: len(docs)}
			if len(docs) > 0 {
				entry.hash, entry.path = docs[0].FileHash, docs[0].Path
			}
			seen[path] = entry
		}
		total += len(docs)
		scan.documents = append(scan.documents, docs...)
		return nil
	}

	for _, dir := range ds.config.IndexDirs {
		fullPath := dir
		if !filepath.IsAbs(dir) {
			fullPath = filepath.Join(ds.config.RepoRoot, dir)
		}

		info, err := os.Stat(fullPath)
		if err != nil {
			unavailable(fullPath, err)
			continue
		}

		if !info.IsDir() {
			if ds.shouldSkipPath(fullPath, false) {
				continue
			}
			if ds.supportedSourceType(fullPath) != "" {
				if err := collect(fullPath); err != nil {
					unavailable(fullPath, err)
				}
			}
			continue
		}

		// DirFS follows a configured directory symlink while WalkDir still skips
		// directory symlinks encountered below it, avoiding recursive link cycles.
		err = fs.WalkDir(os.DirFS(fullPath), ".", func(rel string, d fs.DirEntry, err error) error {
			path := filepath.Join(fullPath, rel)
			if err != nil {
				unavailable(path, err)
				return nil
			}
			if rel != "." && ds.shouldSkipPath(path, d.IsDir()) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() && ds.supportedSourceType(path) != "" {
				if err := collect(path); err != nil {
					unavailable(path, err)
				}
			}
			return nil
		})
		if err != nil {
			unavailable(fullPath, err)
		}
	}

	ds.seenMu.Lock()
	ds.seen = seen
	ds.seenMu.Unlock()
	scan.total = total

	ds.logger.Info("Collected documents",
		zap.Strings("index_dirs", ds.config.IndexDirs),
		zap.Int("files_considered", considered),
		zap.Int("files_without_documents", empty),
		zap.Int("files_unchanged", unchanged),
		zap.Int("documents", total))

	return scan
}

// readUnread replaces the placeholders of unchanged files with their chunks.
func (ds *documentService) readUnread(docs []document) ([]document, error) {
	loaded := make([]document, 0, len(docs))
	for _, doc := range docs {
		if doc.unreadSource == "" {
			loaded = append(loaded, doc)
			continue
		}
		info, err := os.Stat(doc.unreadSource)
		if err != nil {
			return nil, fmt.Errorf("source changed during indexing; retry: %w", err)
		}
		chunks, err := ds.processFile(doc.unreadSource, info.ModTime())
		if err != nil {
			return nil, fmt.Errorf("source changed during indexing; retry: %w", err)
		}
		loaded = append(loaded, chunks...)
	}
	return loaded, nil
}

// probeText returns the text of the first chunk that can be read, for detecting
// the embedding model. An unchanged file can have become unreadable since it was
// cached, and one such file must not stop the whole run.
func (ds *documentService) probeText(docs []document) (string, error) {
	var firstErr error
	for i := range docs {
		chunks, err := ds.readUnread(docs[i : i+1])
		if err != nil {
			ds.logger.Warn("Unchanged file can no longer be read", zap.String("path", docs[i].Path), zap.Error(err))
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if len(chunks) > 0 {
			return chunks[0].Content, nil
		}
	}
	return "", firstErr
}

func (ds *documentService) processFile(path string, modTime time.Time) ([]document, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %w", err)
	}

	relPath := ds.relPath(path)
	// Content matters here: classifySourceType admits a markdown file outside
	// docs/ when it carries a heading, and that branch is dead unless the body
	// is actually passed in. Callers used to pass "" — every .md outside docs/
	// was dropped without a trace, including files named explicitly in
	// MCP_INDEX_DIRS.
	sourceType := classifySourceType(relPath, "", string(content))
	if sourceType == "" {
		ds.logger.Debug("Skipped file: source type not recognized", zap.String("path", relPath))
		return nil, nil
	}

	cleanContent := string(content)
	if strings.EqualFold(filepath.Ext(path), ".md") {
		cleanContent = ds.removeFrontmatter(cleanContent)
	}
	if ds.config.RedactSecrets {
		cleanContent = redactSensitiveContent(cleanContent)
	}
	title := ds.extractTitle(cleanContent, filepath.Base(path))
	if title == "" {
		title = filepath.Base(path)
	}

	fileHash := calculateFileHash(cleanContent)

	// Markdown documents are chunked along header boundaries with a
	// breadcrumb prefix per chunk (T49 slice 1). All other source types
	// keep the legacy length-based splitter.
	var chunks []string
	if strings.EqualFold(filepath.Ext(path), ".md") {
		chunks = splitMarkdownWithBreadcrumbs(cleanContent, title, ds.config.ChunkSize, ds.config.ChunkOverlap, ds.config.KeepNoise)
		if len(chunks) == 0 {
			chunks = ds.splitIntoChunks(cleanContent)
		}
	} else {
		chunks = ds.splitIntoChunks(cleanContent)
	}

	var docs []document
	for i, chunk := range chunks {
		docs = append(docs, document{
			ID:           fmt.Sprintf("%s-%d", relPath, i),
			Content:      chunk,
			Title:        title,
			Path:         relPath,
			LastModified: modTime,
			FileHash:     fileHash,
		})
	}

	return docs, nil
}

// supportedSourceType gates a path before its content is read. Markdown is
// always admitted: whether it qualifies depends on the body (a heading is
// enough), so the real decision belongs to processFile. Classifying by path
// alone here would drop every .md living outside docs/ — MEMORY.md, AGENTS.md,
// a memory/ folder — even when the operator listed them in MCP_INDEX_DIRS.
func (ds *documentService) supportedSourceType(absPath string) string {
	if strings.EqualFold(filepath.Ext(absPath), ".md") {
		return "docs"
	}
	return classifySourceType(ds.relPath(absPath), "", "")
}

func (ds *documentService) relPath(abs string) string {
	rel, err := filepath.Rel(ds.config.RepoRoot, abs)
	if err != nil {
		return filepath.ToSlash(filepath.Base(abs))
	}
	return filepath.ToSlash(rel)
}

// An unavailable file is preserved only if an active source would still
// admit its logical path. Exclusions can be evaluated without opening it.
func (ds *documentService) admitsPath(logicalPath string) bool {
	target := filepath.Join(ds.config.RepoRoot, filepath.FromSlash(logicalPath))
	if ds.shouldSkipPath(target, false) {
		return false
	}
	for _, source := range ds.config.IndexDirs {
		root := source
		if !filepath.IsAbs(root) {
			root = filepath.Join(ds.config.RepoRoot, root)
		}
		root = filepath.Clean(root)
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		admitted := true
		if rel != "." {
			for dir := filepath.Dir(target); dir != root; dir = filepath.Dir(dir) {
				if ds.shouldSkipPath(dir, true) {
					admitted = false
					break
				}
			}
		}
		if admitted {
			return true
		}
	}
	return false
}

func (ds *documentService) shouldSkipPath(absPath string, isDir bool) bool {
	relPath := ds.relPath(absPath)
	base := filepath.Base(absPath)

	if isDir {
		if _, ok := defaultIndexExcludeDirs[base]; ok {
			return true
		}
		for _, excluded := range ds.config.IndexExcludeDirs {
			cleanExcluded := filepath.ToSlash(filepath.Clean(excluded))
			if cleanExcluded == "" || cleanExcluded == "." {
				continue
			}
			if base == cleanExcluded || relPath == cleanExcluded || strings.HasPrefix(relPath, cleanExcluded+"/") {
				return true
			}
		}
	}

	for _, pattern := range ds.config.IndexExcludeGlobs {
		if globMatches(pattern, relPath) || globMatches(pattern, base) {
			return true
		}
	}

	return false
}

func globMatches(pattern string, value string) bool {
	if pattern == "" {
		return false
	}
	matched, err := pathpkg.Match(pattern, value)
	return err == nil && matched
}

func classifySourceType(docPath string, title string, content string) string {
	pathLower := strings.ToLower(filepath.ToSlash(docPath))
	baseLower := strings.ToLower(filepath.Base(pathLower))
	titleLower := strings.ToLower(title)
	contentLower := strings.ToLower(content)
	ext := strings.ToLower(filepath.Ext(pathLower))

	switch {
	case baseLower == "changelog.md" || strings.Contains(baseLower, "release-notes") || strings.Contains(pathLower, "/changelog") || strings.Contains(titleLower, "release notes"):
		return "changelog"
	case strings.Contains(pathLower, "/runbook") || strings.Contains(pathLower, "runbooks/") || strings.Contains(titleLower, "runbook"):
		return "runbook"
	case strings.Contains(pathLower, "/postmortem") || strings.Contains(pathLower, "postmortems/") || strings.Contains(titleLower, "postmortem"):
		return "postmortem"
	// A why-we-avoid-* filename classifies as dead_end even outside the
	// dead_ends/ folder — the convention is intentional so the source-type
	// signal flows through wherever engineers happen to put such docs.
	case strings.Contains(pathLower, "/dead_end") || strings.Contains(pathLower, "dead_ends/") || strings.Contains(pathLower, "/dead-end") || strings.Contains(pathLower, "dead-ends/") || strings.Contains(titleLower, "dead end") || strings.HasPrefix(baseLower, "why-we-avoid-"):
		return "dead_end"
	case strings.Contains(pathLower, "/adr") || strings.HasPrefix(baseLower, "adr") || strings.Contains(titleLower, "architecture decision"):
		return "adr"
	case strings.Contains(pathLower, "/rfc") || strings.HasPrefix(titleLower, "rfc") || strings.Contains(baseLower, "rfc"):
		return "rfc"
	case strings.Contains(pathLower, ".github/workflows/") || baseLower == ".gitlab-ci.yml" || baseLower == "jenkinsfile":
		return "ci_config"
	case strings.Contains(pathLower, "helm/") || baseLower == "chart.yaml" || baseLower == "chart.yml" || (strings.HasPrefix(baseLower, "values") && (ext == ".yaml" || ext == ".yml")):
		return "helm"
	case strings.Contains(pathLower, "terraform/") || ext == ".tf" || ext == ".tfvars" || ext == ".hcl":
		return "terraform"
	case (ext == ".yaml" || ext == ".yml") && (strings.Contains(pathLower, "/k8s/") || strings.Contains(pathLower, "/kubernetes/") || strings.HasPrefix(baseLower, "deployment.") || strings.HasPrefix(baseLower, "service.") || strings.HasPrefix(baseLower, "ingress.")):
		return "k8s"
	case ext == ".md":
		// Any markdown reaching this point was walked from a configured index
		// dir, so its presence is already the operator's intent. Requiring a
		// docs/ ancestor or a "# " heading dropped whole knowledge bases:
		// memory files written as frontmatter + prose carry neither.
		return "docs"
	case ext == ".yaml" || ext == ".yml":
		if strings.Contains(contentLower, "apiVersion:") && strings.Contains(contentLower, "kind:") {
			return "k8s"
		}
	}

	return ""
}

func (ds *documentService) extractTitle(content, filename string) string {
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimPrefix(line, "# ")
		}
	}
	return strings.TrimSuffix(filename, filepath.Ext(filename))
}

func (ds *documentService) removeFrontmatter(content string) string {
	lines := strings.Split(content, "\n")
	if len(lines) > 1 && strings.TrimSpace(lines[0]) == "---" {
		for i, line := range lines[1:] {
			if strings.TrimSpace(line) == "---" {
				return strings.Join(lines[i+2:], "\n")
			}
		}
	}
	return content
}

// splitIntoChunks is the non-Markdown path. T118 folded its body into
// splitTextByBudget: the two were near-copies by design, which meant the same
// rune-boundary defect lived in both and would have had to be fixed in both.
func (ds *documentService) splitIntoChunks(content string) []string {
	return splitTextByBudget(content, ds.config.ChunkSize, ds.config.ChunkOverlap)
}

func redactSensitiveContent(content string) string {
	return secrets.RedactDocument(content)
}
