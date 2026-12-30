package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseArchiveRoots_DeduplicatesPreservingOrder(t *testing.T) {
	// Absolute paths, with duplicates scattered and mixed with extra spaces.
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a b"), filepath.Join(root, "c"), filepath.Join(root, "e")
	raw := strings.Join([]string{a, b, a, " ", " " + b + " ", c}, string(filepath.ListSeparator))
	got := parseArchiveRoots(raw, root)
	want := []string{a, b, c}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseArchiveRoots dedup failed\n got=%v\nwant=%v", got, want)
	}
}

func TestParseArchiveRoots_EmptyAndWhitespaceOnly(t *testing.T) {
	if got := parseArchiveRoots("", "/root"); got != nil {
		t.Fatalf("empty string should return nil, got %v", got)
	}
	if got := parseArchiveRoots("   ", "/root"); got != nil {
		t.Fatalf("whitespace-only should return nil, got %v", got)
	}
	if got := parseArchiveRoots(strings.Repeat(string(filepath.ListSeparator)+" ", 3), "/root"); got != nil {
		t.Fatalf("separator-only should return nil, got %v", got)
	}
}

func TestParseArchiveRoots_RelativeJoinedToRoot(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	raw := strings.Join([]string{"archive", other, "archive"}, string(filepath.ListSeparator))
	got := parseArchiveRoots(raw, root)
	want := []string{filepath.Join(root, "archive"), other}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("relative-join dedup failed\n got=%v\nwant=%v", got, want)
	}
}
