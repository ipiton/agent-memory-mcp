package vectorstore

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestOptimizeKeywordIndexKeepsResultsAndThrottles(t *testing.T) {
	store := newTestStore(t)
	// Many small writes leave many FTS5 segments behind.
	for i := 0; i < 40; i++ {
		var chunks []Chunk
		for j := 0; j < 5; j++ {
			n := i*5 + j
			chunks = append(chunks, Chunk{
				ID:      fmt.Sprintf("c%d", n),
				DocPath: fmt.Sprintf("docs/f%d.md", i),
				Content: fmt.Sprintf("rollout number %d with canary step %d", n, n%7),
			})
		}
		if err := store.Upsert(chunks); err != nil {
			t.Fatal(err)
		}
	}
	// Replaced chunks leave tombstones that the merge has to drop.
	if err := store.Upsert([]Chunk{{ID: "c3", DocPath: "docs/f0.md", Content: "rollout number 3 replaced canary"}}); err != nil {
		t.Fatal(err)
	}
	before := keywordIDs(t, store, "canary rollout")

	now := time.Now()
	merged, err := store.optimizeKeywordIndex(now)
	if err != nil || !merged {
		t.Fatalf("optimize = %v, %v, want merged", merged, err)
	}
	if got := keywordIDs(t, store, "canary rollout"); !reflect.DeepEqual(got, before) {
		t.Fatalf("results changed by the merge: %v, want %v", got, before)
	}
	if merged, err := store.optimizeKeywordIndex(now.Add(time.Hour)); err != nil || merged {
		t.Fatalf("second optimize within the interval = %v, %v, want skipped", merged, err)
	}
	if merged, err := store.optimizeKeywordIndex(now.Add(keywordOptimizeInterval + time.Minute)); err != nil || !merged {
		t.Fatalf("optimize after the interval = %v, %v, want merged", merged, err)
	}
}

func TestOptimizeKeywordIndexDoesNotStampUnfinishedMerge(t *testing.T) {
	store := newTestStore(t)
	for i := 0; i < 10; i++ {
		if err := store.Upsert([]Chunk{{ID: fmt.Sprintf("c%d", i), DocPath: fmt.Sprintf("docs/f%d.md", i), Content: "canary rollout"}}); err != nil {
			t.Fatal(err)
		}
	}
	// One slice can do work but never sees the empty slice that ends a merge.
	saved := keywordMergeMaxSlices
	keywordMergeMaxSlices = 1
	merged, err := store.optimizeKeywordIndex(time.Now())
	keywordMergeMaxSlices = saved
	if err == nil || merged {
		t.Fatalf("cut-short optimize = %v, %v, want an error", merged, err)
	}
	if _, err := store.GetMetadata(keywordOptimizedAtKey); !errors.Is(err, ErrMetadataNotFound) {
		t.Fatalf("unfinished merge was stamped (metadata err = %v)", err)
	}
	if merged, err := store.optimizeKeywordIndex(time.Now()); err != nil || !merged {
		t.Fatalf("next optimize = %v, %v, want merged", merged, err)
	}
}

func TestStartKeywordOptimizeStopsWithStore(t *testing.T) {
	store := newTestStore(t)
	if err := store.Upsert([]Chunk{{ID: "a", DocPath: "docs/a.md", Content: "canary"}}); err != nil {
		t.Fatal(err)
	}
	store.StartKeywordOptimize()
	store.StartKeywordOptimize() // a second call while one runs is a no-op
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}
