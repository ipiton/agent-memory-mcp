package vectorstore

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/dbutil"
	"go.uber.org/zap"
)

// An FTS5 index that takes writes for weeks ends up as a stack of segments, and
// with contentless_delete every segment keeps a tombstone list that each hit is
// checked against. On the live index (120k chunks, 64 MB of FTS data) merging it
// into one segment cut the CPU of a keyword search by about a quarter. The merge
// rewrites the whole index, so it runs at most once a day, after an indexing run
// that changed something, and in short slices: a single 'optimize' holds the
// write lock for about 9 seconds.
const (
	keywordOptimizedAtKey   = "keyword_optimized_at"
	keywordOptimizeInterval = 24 * time.Hour

	// A slice of this many pages takes about a tenth of a second on an idle
	// machine, which is how long a writer in another process may have to wait.
	keywordMergePages = 200
	keywordMergePause = 25 * time.Millisecond
)

// A safety stop: the live index is about 16k pages. A var so a test can cut it.
var keywordMergeMaxSlices = 5000

// StartKeywordOptimize merges the keyword index in the background, if it has not
// been done within the last day. It returns at once; a closing store stops the
// merge between two slices.
func (s *SQLiteStore) StartKeywordOptimize() {
	s.mu.Lock()
	if s.keywordOptimizing {
		s.mu.Unlock()
		return
	}
	select {
	case <-s.stop:
		s.mu.Unlock()
		return
	default:
	}
	s.keywordOptimizing = true
	s.bg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.bg.Done()
		defer func() {
			s.mu.Lock()
			s.keywordOptimizing = false
			s.mu.Unlock()
		}()
		began := time.Now()
		merged, err := s.optimizeKeywordIndex(time.Now())
		switch {
		case err != nil && !errors.Is(err, errKeywordBuildStopped):
			// Another process may hold the write lock; the next run tries again.
			s.logger.Warn("Keyword index optimize failed", zap.Error(err))
		case merged:
			s.logger.Info("Keyword index optimized", zap.Duration("took", time.Since(began)))
		}
	}()
}

// optimizeKeywordIndex reports whether it merged the index: false when the last
// merge is recent enough.
func (s *SQLiteStore) optimizeKeywordIndex(now time.Time) (bool, error) {
	if err := s.waitKeywordIndex(); err != nil {
		return false, err
	}
	if stored, err := s.GetMetadata(keywordOptimizedAtKey); err == nil {
		if at, err := time.Parse(time.RFC3339, stored); err == nil && now.Sub(at) < keywordOptimizeInterval {
			return false, nil
		}
	} else if !errors.Is(err, ErrMetadataNotFound) {
		return false, err
	}

	// total_changes() is per connection, so every slice goes through this one.
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()

	// The first, negative slice puts all segments on one level, the following
	// ones continue the merge; two or fewer changes mean there was no work left.
	pages := -keywordMergePages
	finished := false
	for slice := 0; slice < keywordMergeMaxSlices && !finished; slice++ {
		select {
		case <-s.stop:
			return false, errKeywordBuildStopped
		default:
		}
		var before, after int64
		if err := conn.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&before); err != nil {
			return false, err
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO `+ftsTable+`(`+ftsTable+`, rank) VALUES('merge', `+strconv.Itoa(pages)+`)`); err != nil {
			if dbutil.IsBusy(err) {
				// The next slice retries; a merge in progress survives in the index.
				time.Sleep(keywordMergePause)
				continue
			}
			return false, fmt.Errorf("merge keyword index: %w", err)
		}
		if err := conn.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&after); err != nil {
			return false, err
		}
		pages = keywordMergePages
		if after-before < 2 {
			finished = true
			continue
		}
		select {
		case <-s.stop:
			return false, errKeywordBuildStopped
		case <-time.After(keywordMergePause):
		}
	}
	// Stamping an unfinished merge would put off the rest of it for a whole day.
	if !finished {
		return false, fmt.Errorf("merge keyword index: not finished after %d slices", keywordMergeMaxSlices)
	}
	return true, s.SetMetadata(keywordOptimizedAtKey, now.UTC().Format(time.RFC3339))
}
