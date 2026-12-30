package rag

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/vectorstore"
	"go.uber.org/zap"
)

const indexRootResolvedMetadataKey = "index_root_resolved"

func (re *Engine) IndexDocuments(ctx context.Context) error {
	if re == nil || re.docService == nil || re.vecService == nil {
		return fmt.Errorf("RAG engine not available")
	}

	// Serialise all indexing runs (foreground tool + background watcher) so
	// they never write to vectors.db concurrently. See Engine.indexMu.
	re.indexMu.Lock()
	defer re.indexMu.Unlock()

	// Register under the same lock as BeginStop so it cannot miss a run
	// entering between the stop check and publication of its cancel function.
	re.mu.Lock()
	select {
	case <-re.stopWatcher:
		re.mu.Unlock()
		return context.Canceled
	default:
	}
	ctx, cancel := context.WithCancel(ctx)
	re.cancelIndex = cancel
	re.mu.Unlock()
	defer func() {
		cancel()
		re.mu.Lock()
		re.cancelIndex = nil
		re.mu.Unlock()
	}()
	if err := ctx.Err(); err != nil {
		return err
	}

	startTime := time.Now().UTC()
	// Store the resolved root so retargeting a root symlink cannot authorize
	// another tree's indexed text on the next server startup.
	indexRoot, rootResolutionErr := filepath.EvalSymlinks(re.repoRoot)
	if rootResolutionErr != nil {
		indexRoot = re.repoRoot
	}
	// chunkerVersion bumps trigger a full rebuild on next IndexDocuments.
	//   char-v1     — naive char-budget splitter (initial)
	//   skeleton-v1 — T49: Markdown skeleton tree + breadcrumb prefix +
	//                 section-aware boundaries + heuristic noise filter.
	//   skeleton-v2 — T143: a Markdown table is cut between rows only, and a
	//                 piece that starts among its rows repeats its header.
	// Older indices upgrade automatically on the next index call.
	const chunkerVersion = "skeleton-v2"

	scan := re.docService.collectDocuments()
	if err := ctx.Err(); err != nil {
		return err
	}
	allDocs := scan.documents

	store := re.vecService.store
	oldModel, _ := store.GetMetadata("embedding_model")
	oldChunker, _ := store.GetMetadata("chunker_version")
	indexState, _ := store.GetMetadata(indexStateMetadataKey)

	probeText, err := re.docService.probeText(allDocs)
	if err != nil {
		return err
	}

	needsRebuild := false
	currentModel := ""
	if oldModel != "" && len(allDocs) > 0 {
		currentModel, err = re.vecService.detectModelID(ctx, probeText)
		if err != nil {
			return fmt.Errorf("failed to detect current embedding model: %w", err)
		}
		if oldModel != currentModel {
			re.logger.Warn("Embedding model changed - full rebuild required",
				zap.String("old_model", oldModel),
				zap.String("current_model", currentModel),
			)
			needsRebuild = true
		}
	}
	// Without a stored model nothing has been embedded yet, so an unreachable
	// embedder here means there is no model rather than an outage. A stored model
	// keeps the error above: its vectors must not be replaced by text alone.
	wasKeywordOnly, _ := store.GetMetadata(keywordOnlyMetadataKey)
	// A deletion-only partial scan can retain files without probing a model.
	keywordOnly := len(allDocs) == 0 && wasKeywordOnly == "true"
	if re.vecService.config.KeywordFallback && oldModel == "" && len(allDocs) > 0 {
		model, err := re.vecService.detectModelID(ctx, probeText)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			re.logger.Warn("No embedding model available, indexing for keyword search only", zap.Error(err))
			keywordOnly = true
		case wasKeywordOnly == "true":
			re.logger.Info("Embedding model is available now, rebuilding the keyword-only index")
			currentModel = model
			needsRebuild = true
		default:
			currentModel = model
		}
	}
	if oldChunker != "" && oldChunker != chunkerVersion {
		re.logger.Warn("Chunker version changed - full rebuild required")
		needsRebuild = true
	}

	indexedFiles, err := store.GetAllIndexedFiles()
	if err != nil {
		indexedFiles = make(map[string]*vectorstore.IndexedFileInfo)
	}

	// A dirty index is one whose last run did not finish: the process was
	// stopped, or some files failed. That used to force a full rebuild, which on
	// a large corpus outlives the next restart and so never finished. Records
	// are written only for files whose chunks are all stored, so what an
	// interrupted run can leave behind is a record whose chunks are gone or
	// partial — found by counting them. Only those files are indexed again.
	if indexState == indexStateDirty && !needsRebuild {
		stale, err := markStaleRecords(store, indexedFiles)
		if err != nil {
			return fmt.Errorf("failed to check indexed files against stored chunks: %w", err)
		}
		re.logger.Warn("Index state marked dirty - re-indexing files whose chunks do not match their record",
			zap.Int("stale_files", stale))
	}

	oldRoot, _ := store.GetMetadata(indexRootMetadataKey)
	oldResolvedRoot, _ := store.GetMetadata(indexRootResolvedMetadataKey)
	sameRoot := oldRoot == indexRoot
	if !sameRoot && oldRoot != "" && oldResolvedRoot != oldRoot && rootResolutionErr == nil {
		// Legacy writers recorded the configured alias instead of its target.
		if resolvedOld, err := filepath.EvalSymlinks(oldRoot); err == nil && resolvedOld == indexRoot {
			sameRoot = true
		}
	}
	if !sameRoot && !re.allowRootChange {
		if err := re.checkIndexRootChange(oldRoot, allDocs, indexedFiles); err != nil {
			return err
		}
	}

	if len(allDocs) == 0 && len(indexedFiles) == 0 && !needsRebuild {
		return fmt.Errorf("no documents found to index")
	}

	if !sameRoot && re.allowRootChange && rootResolutionErr == nil {
		// An explicit replacement must not import unscanned records from the old root.
		scan.unavailablePaths = nil
	}
	protectedFiles := 0
	for path := range indexedFiles {
		if re.preservesUnavailablePath(scan, path) {
			protectedFiles++
		}
	}
	if !sameRoot && protectedFiles > 0 {
		if rootResolutionErr != nil {
			return fmt.Errorf("cannot resolve the index root while %d indexed file(s) are unavailable: %w", protectedFiles, rootResolutionErr)
		}
		return fmt.Errorf("cannot adopt the index from a different or unknown root while %d indexed file(s) are unavailable; restore the sources or use --allow-root-change", protectedFiles)
	}
	if needsRebuild && protectedFiles > 0 {
		return fmt.Errorf("cannot rebuild index while %d indexed file(s) are unavailable; restore sources or remove them from MCP_INDEX_DIRS and retry", protectedFiles)
	}
	toAdd, toRemove := re.calculateScanChanges(scan, indexedFiles, needsRebuild)
	// Read before anything is deleted, so a file lost since the scan fails the
	// run while its old chunks are still in place.
	if toAdd, err = re.docService.readUnread(toAdd); err != nil {
		return err
	}
	// An unavailable source alone is not an index update. A legacy alias still
	// needs its resolved root published before document_context can read it.
	if oldRoot == indexRoot && oldResolvedRoot == indexRoot && len(scan.unavailablePaths) > 0 && len(toAdd) == 0 && len(toRemove) == 0 && !needsRebuild && indexState != indexStateDirty {
		return nil
	}

	re.logger.Info("Indexing analysis",
		zap.Int("total_documents", scan.total),
		zap.Int("indexed_files", len(indexedFiles)),
		zap.Int("documents_to_add", len(toAdd)),
		zap.Int("files_to_remove", len(toRemove)),
		zap.Bool("force_rebuild", needsRebuild),
	)

	// Records go before their chunks: a record without chunks would claim a
	// file is indexed, while chunks without a record are swept as orphans.
	if err := store.CommitIndexState(vectorstore.IndexStateUpdate{
		Metadata: map[string]string{
			indexStateMetadataKey: indexStateDirty,
			indexStartedAtKey:     startTime.Format(time.RFC3339),
		},
		DeleteFilePaths: toRemove,
	}); err != nil {
		return fmt.Errorf("failed to mark index state dirty: %w", err)
	}

	if len(toRemove) > 0 {
		re.logger.Info("Removing deleted documents", zap.Int("count", len(toRemove)))
		for _, filePath := range toRemove {
			if err := re.vecService.removeDocument(filePath); err != nil {
				return fmt.Errorf("failed to remove indexed document %q: %w", filePath, err)
			}
		}
	}

	// Once the old index is gone, stamp what the new one is built with. A
	// rebuild stopped after this point resumes as an ordinary run: the files it
	// finished are recorded and skipped, the rest are indexed. Stamped before
	// the removal finished, a restart would keep old vectors under the new
	// model's name.
	if needsRebuild {
		stamp := map[string]string{"chunker_version": chunkerVersion}
		if currentModel != "" {
			stamp["embedding_model"] = currentModel
		}
		if keywordOnly {
			stamp[keywordOnlyMetadataKey] = "true"
		} else if wasKeywordOnly != "" {
			stamp[keywordOnlyMetadataKey] = ""
		}
		if err := store.CommitIndexState(vectorstore.IndexStateUpdate{Metadata: stamp}); err != nil {
			return fmt.Errorf("failed to record the rebuild: %w", err)
		}
	}

	indexedModel := oldModel
	failedFiles := make(map[string]struct{})

	if len(toAdd) > 0 {
		re.logger.Info("Starting to index documents", zap.Int("count", len(toAdd)))

		chunkCountsByFile := make(map[string]int)
		pendingChunks := make(map[string]int)
		docsByID := make(map[string]document, len(toAdd))
		for _, doc := range toAdd {
			chunkCountsByFile[doc.Path]++
			pendingChunks[doc.Path]++
			docsByID[doc.ID] = doc
		}

		// Build a content-hash → embedding reuse map from the existing chunks of
		// each file we're about to re-index, BEFORE deleting them. Structure-aware
		// chunking (T49) keeps unchanged sections byte-identical, so editing one
		// section of a large file reuses the embeddings of every other section
		// instead of re-embedding the whole file (T70 incremental re-index).
		// Skipped on a full rebuild: the model or chunker may have changed, so old
		// vectors are not reusable.
		reuseEmbeddings := make(map[string][]float32)
		if !needsRebuild {
			for path := range chunkCountsByFile {
				existing, err := re.vecService.store.ChunksByDocPath(path)
				if err != nil {
					re.logger.Warn("Failed to load existing chunks for reuse",
						zap.String("path", path), zap.Error(err))
					continue
				}
				for _, c := range existing {
					if len(c.Embedding) > 0 {
						reuseEmbeddings[calculateFileHash(c.Content)] = c.Embedding
					}
				}
			}
		}

		// Delete old chunks before re-indexing to prevent stale data.
		// Upsert (INSERT OR REPLACE) only replaces by chunk ID; if chunk
		// count changes, orphaned chunks with higher indices would remain.
		cleanedPaths := make(map[string]struct{})
		for _, doc := range toAdd {
			if _, done := cleanedPaths[doc.Path]; done {
				continue
			}
			cleanedPaths[doc.Path] = struct{}{}
			if err := re.vecService.removeDocument(doc.Path); err != nil {
				re.logger.Warn("Failed to clean old chunks before re-index",
					zap.String("path", doc.Path), zap.Error(err))
			}
		}

		batchSize := 50
		totalBatches := (len(toAdd) + batchSize - 1) / batchSize
		currentBatchModel := ""

		for batchNum := 0; batchNum < totalBatches; batchNum++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			start := batchNum * batchSize
			end := start + batchSize
			if end > len(toAdd) {
				end = len(toAdd)
			}
			batch := toAdd[start:end]

			re.logger.Info("Processing batch",
				zap.Int("batch", batchNum+1),
				zap.Int("total", totalBatches))

			var result *indexResult
			if keywordOnly {
				result, err = re.vecService.indexKeywordOnly(batch)
			} else {
				result, err = re.vecService.indexDocuments(ctx, batch, reuseEmbeddings)
			}
			if err != nil {
				return fmt.Errorf("failed to index: %w", err)
			}
			if result.ModelID != "" {
				if currentBatchModel == "" {
					currentBatchModel = result.ModelID
				} else if currentBatchModel != result.ModelID {
					return fmt.Errorf("embedding model changed during indexing: started with %s, got %s", currentBatchModel, result.ModelID)
				}
			}

			for _, failedID := range result.FailedIDs {
				doc, ok := docsByID[failedID]
				if !ok {
					continue
				}
				failedFiles[doc.Path] = struct{}{}
			}

			// A file is recorded as soon as its last chunk is stored, not at the
			// end of the run, so a run that is stopped keeps what it finished.
			var completed []*vectorstore.IndexedFileInfo
			for _, successID := range result.SuccessIDs {
				doc, ok := docsByID[successID]
				if !ok {
					continue
				}
				pendingChunks[doc.Path]--
				if pendingChunks[doc.Path] != 0 {
					continue
				}
				if _, failed := failedFiles[doc.Path]; failed {
					continue
				}

				fileHash := doc.FileHash
				if fileHash == "" {
					fileHash = calculateFileHash(doc.Content)
				}

				completed = append(completed, &vectorstore.IndexedFileInfo{
					FilePath:   doc.Path,
					Hash:       fileHash,
					ModTime:    doc.LastModified,
					Size:       int64(len(doc.Content)),
					ChunkCount: chunkCountsByFile[doc.Path],
				})
			}
			if len(completed) > 0 {
				if err := store.CommitIndexState(vectorstore.IndexStateUpdate{UpsertFiles: completed}); err != nil {
					return fmt.Errorf("failed to record indexed files: %w", err)
				}
			}

			if len(failedFiles) > 0 {
				re.logger.Warn("Files with failed chunks will be re-indexed next cycle",
					zap.Int("failed_files", len(failedFiles)))
			}

			re.logger.Info("Batch indexed",
				zap.Int("success", len(result.SuccessIDs)),
				zap.Int("failed", len(result.FailedIDs)))

			if batchNum < totalBatches-1 {
				time.Sleep(50 * time.Millisecond)
			}
		}

		if currentBatchModel != "" {
			indexedModel = currentBatchModel
		}
	}

	// A failed file's old record, if any, would claim chunks this run deleted.
	deletePaths := make([]string, 0, len(failedFiles))
	for filePath := range failedFiles {
		deletePaths = append(deletePaths, filePath)
	}
	sort.Strings(deletePaths)

	if resolved, err := filepath.EvalSymlinks(re.repoRoot); err == nil && resolved != indexRoot {
		return fmt.Errorf("index source root changed during indexing; retry")
	}

	resolvedRoot := ""
	if rootResolutionErr == nil {
		resolvedRoot = indexRoot
	} else if oldRoot == indexRoot {
		resolvedRoot = oldResolvedRoot
	}
	finalMetadata := map[string]string{
		"chunker_version":            chunkerVersion,
		indexRootMetadataKey:         indexRoot,
		indexRootResolvedMetadataKey: resolvedRoot,
		indexStateMetadataKey:        indexStateReady,
		indexStartedAtKey:            startTime.Format(time.RFC3339),
		"last_indexed":               time.Now().UTC().Format(time.RFC3339),
	}
	if indexedModel != "" {
		finalMetadata["embedding_model"] = indexedModel
	}
	if len(failedFiles) > 0 || (indexState == indexStateDirty && protectedFiles > 0) {
		finalMetadata[indexStateMetadataKey] = indexStateDirty
	}
	if keywordOnly {
		finalMetadata[keywordOnlyMetadataKey] = "true"
	} else if wasKeywordOnly != "" {
		finalMetadata[keywordOnlyMetadataKey] = ""
	}

	if err := store.CommitIndexState(vectorstore.IndexStateUpdate{
		Metadata:        finalMetadata,
		DeleteFilePaths: deletePaths,
	}); err != nil {
		return fmt.Errorf("failed to commit index state: %w", err)
	}

	// Remove orphan chunks that survived a failed removeDocument during re-indexing.
	if orphans, err := store.CleanOrphans(); err != nil {
		re.logger.Warn("Post-indexing orphan cleanup failed", zap.Error(err))
	} else if orphans > 0 {
		re.logger.Info("Post-indexing orphan cleanup", zap.Int("removed", orphans))
	}
	if len(toAdd) > 0 || len(toRemove) > 0 {
		store.StartKeywordOptimize()
	}

	duration := time.Since(startTime)
	re.logger.Info("Indexing completed", zap.Duration("duration", duration))

	if len(failedFiles) > 0 {
		return fmt.Errorf("indexing completed with %d failed file(s); index state remains dirty for recovery", len(failedFiles))
	}

	return nil
}

// AllowRootChange lets the next indexing runs replace an index built from
// another root. Only an explicit operator request should set it.
func (re *Engine) AllowRootChange() {
	re.indexMu.Lock()
	defer re.indexMu.Unlock()
	re.allowRootChange = true
}

// checkIndexRootChange (T161) refuses a run that would wipe an index built from
// another root. Indexed paths are relative to the root, so another project's
// files look deleted, and a server merely started there would remove them.
//
// A changed root alone is not enough: a moved repository keeps its relative
// paths and has nothing to lose. An index with no recorded root predates the
// stamp and is judged the same way.
func (re *Engine) checkIndexRootChange(oldRoot string, currentDocs []document, indexedFiles map[string]*vectorstore.IndexedFileInfo) error {
	_, toRemove := re.calculateIndexChanges(currentDocs, indexedFiles, false)
	if len(toRemove)*2 <= len(indexedFiles) {
		return nil
	}
	if oldRoot == "" {
		oldRoot = "an unrecorded root"
	}
	return fmt.Errorf("refusing to index %s: the index was built from %s and this run would remove %d of its %d files; "+
		"give this project its own MCP_DATA_PATH, or run `agent-memory-mcp index --allow-root-change` to replace the index",
		re.repoRoot, oldRoot, len(toRemove), len(indexedFiles))
}

func (re *Engine) preservesUnavailablePath(scan documentScan, path string) bool {
	return scan.isUnavailable(path) && re.docService.admitsPath(path)
}

// A failed scan cannot establish deletions or replacements under its path.
func (re *Engine) calculateScanChanges(scan documentScan, indexedFiles map[string]*vectorstore.IndexedFileInfo, forceRebuild bool) ([]document, []string) {
	toAdd, toRemove := re.calculateIndexChanges(scan.documents, indexedFiles, forceRebuild)
	safeAdd := toAdd[:0]
	for _, doc := range toAdd {
		if !re.preservesUnavailablePath(scan, doc.Path) {
			safeAdd = append(safeAdd, doc)
		}
	}
	safeRemove := toRemove[:0]
	for _, path := range toRemove {
		if !re.preservesUnavailablePath(scan, path) {
			safeRemove = append(safeRemove, path)
		}
	}
	return safeAdd, safeRemove
}

func (re *Engine) calculateIndexChanges(currentDocs []document, indexedFiles map[string]*vectorstore.IndexedFileInfo, forceRebuild bool) (toAdd []document, toRemove []string) {
	if forceRebuild {
		toAdd = append(toAdd, currentDocs...)
		for filePath := range indexedFiles {
			toRemove = append(toRemove, filePath)
		}
		return toAdd, toRemove
	}

	// Group docs by path for O(1) lookup
	docsByPath := make(map[string][]document)
	for _, doc := range currentDocs {
		docsByPath[doc.Path] = append(docsByPath[doc.Path], doc)
	}

	for filePath := range indexedFiles {
		if _, exists := docsByPath[filePath]; !exists {
			toRemove = append(toRemove, filePath)
		}
	}

	addedFiles := make(map[string]bool)

	for path, docs := range docsByPath {
		if addedFiles[path] {
			continue
		}

		indexed, exists := indexedFiles[path]
		if forceRebuild || !exists {
			toAdd = append(toAdd, docs...)
			addedFiles[path] = true
			continue
		}

		fileHash := docs[0].FileHash
		if fileHash == "" {
			fileHash = calculateFileHash(docs[0].Content)
		}

		if indexed.Hash != fileHash || indexed.ModTime.Before(docs[0].LastModified) {
			toAdd = append(toAdd, docs...)
			addedFiles[path] = true
		}
	}

	return toAdd, toRemove
}

// markStaleRecords clears the hash of every record whose stored chunk count
// differs from the one it claims, so calculateIndexChanges indexes that file
// again. The record itself stays, so a file deleted since is still removed.
func markStaleRecords(store vectorstore.Store, indexedFiles map[string]*vectorstore.IndexedFileInfo) (int, error) {
	counts, err := store.ChunkCountsByDocPath()
	if err != nil {
		return 0, err
	}
	stale := 0
	for path, info := range indexedFiles {
		if counts[path] == info.ChunkCount {
			continue
		}
		cleared := *info
		cleared.Hash = ""
		indexedFiles[path] = &cleared
		stale++
	}
	return stale, nil
}

func (re *Engine) autoIndexIfNeeded() {
	select {
	case <-time.After(2 * time.Second):
	case <-re.stopWatcher:
		return
	}

	// Asked only on start, not by the watcher: a model appearing is worth one
	// probe per run, not one per tick.
	keywordOnly, _ := re.vecService.store.GetMetadata(keywordOnlyMetadataKey)
	if keywordOnly == "true" || re.needsIndexing() {
		re.logger.Info("Index needs updating, starting auto-indexing")
		re.indexWithLock("initial_startup")
	} else {
		re.logger.Info("Index is up to date, skipping auto-indexing")
	}
}

func (re *Engine) startFileWatcher() {
	interval := re.config.RAG.WatchInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}

	debounceDuration := re.config.RAG.DebounceDuration
	if debounceDuration <= 0 {
		debounceDuration = 30 * time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Keep the delayed work in the tracked watcher. Stopping an AfterFunc
	// timer cannot wait for an indexing callback that has already started.
	var debounce <-chan time.Time
	for {
		select {
		case <-re.stopWatcher:
			return
		case <-ticker.C:
			if re.needsIndexing() {
				debounce = time.After(debounceDuration)
			}
		case <-debounce:
			debounce = nil
			re.indexWithLock("file_watcher")
		}
	}
}

func (re *Engine) indexWithLock(trigger string) {
	re.mu.Lock()
	if re.indexing {
		re.mu.Unlock()
		re.logger.Debug("Indexing already in progress, skipping", zap.String("trigger", trigger))
		return
	}
	re.indexing = true
	re.mu.Unlock()

	defer func() {
		re.mu.Lock()
		re.indexing = false
		re.mu.Unlock()
	}()

	re.logger.Info("Starting indexing", zap.String("trigger", trigger))
	err := re.IndexDocuments(context.Background())
	if err != nil {
		re.logger.Error("Indexing failed", zap.Error(err), zap.String("trigger", trigger))
	} else {
		re.logger.Info("Indexing completed successfully", zap.String("trigger", trigger))
		re.mu.Lock()
		re.lastIndexCheck = time.Now()
		re.mu.Unlock()
	}
}

func (re *Engine) needsIndexing() bool {
	store := re.vecService.store

	// An unfinished run can leave files whose records outlived their chunks;
	// only IndexDocuments counts them, so a dirty index always gets a run.
	if state, _ := store.GetMetadata(indexStateMetadataKey); state == indexStateDirty {
		re.logger.Info("Index state is dirty, indexing required", zap.String("repo_root", re.repoRoot))
		return true
	}

	indexedFiles, err := store.GetAllIndexedFiles()
	if err != nil {
		re.logger.Warn("Failed to get indexed files from store, indexing required",
			zap.Error(err),
			zap.String("store_type", "SQLiteStore"),
		)
		return true
	}
	if len(indexedFiles) == 0 {
		re.logger.Info("No indexed files found, indexing required",
			zap.String("repo_root", re.repoRoot),
		)
		return true
	}

	scan := re.docService.collectDocuments()
	toAdd, toRemove := re.calculateScanChanges(scan, indexedFiles, false)

	needsIndex := len(toAdd) > 0 || len(toRemove) > 0
	if needsIndex {
		re.logger.Info("Index needs updating",
			zap.Int("indexed", len(indexedFiles)),
			zap.Int("current", scan.total),
			zap.Int("to_add", len(toAdd)),
			zap.Int("to_remove", len(toRemove)),
			zap.String("repo_root", re.repoRoot),
		)
	} else {
		re.logger.Debug("Index is up to date",
			zap.Int("indexed", len(indexedFiles)),
			zap.Int("current", scan.total),
		)
	}

	return needsIndex
}

// === Vector Service ===
