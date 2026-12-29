package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecentStoreCachesAndSorts(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "dl")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	a := filepath.Join(outDir, "a.oga")
	b := filepath.Join(outDir, "b.oga")
	if err := os.WriteFile(a, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	newTime := time.Now()
	if err := os.Chtimes(a, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(b, newTime, newTime); err != nil {
		t.Fatal(err)
	}

	countFile := filepath.Join(root, "probe-count")
	script := filepath.Join(root, "fake-ffprobe.sh")
	body := fmt.Sprintf(`#!/bin/sh
echo x >> "%s"
printf '{"format":{"tags":{"title":"Title","artist":"Artist"}}}'
`, countFile)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	store := NewRecentStore(script)
	items, err := store.Get(context.Background(), root, "dl")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].URL != filepath.Join("dl", "b.oga") {
		t.Fatalf("first item = %q, want newest file b.oga", items[0].URL)
	}
	if got := probeCount(t, countFile); got != 2 {
		t.Fatalf("probe count = %d, want 2", got)
	}

	// Unchanged files should be served from cache.
	if _, err := store.Get(context.Background(), root, "dl"); err != nil {
		t.Fatal(err)
	}
	if got := probeCount(t, countFile); got != 2 {
		t.Fatalf("probe count after cached scan = %d, want 2", got)
	}

	// Changing a file invalidates only that entry.
	if err := os.WriteFile(a, []byte("changed content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(context.Background(), root, "dl"); err != nil {
		t.Fatal(err)
	}
	if got := probeCount(t, countFile); got != 3 {
		t.Fatalf("probe count after file change = %d, want 3", got)
	}
}

func probeCount(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Fields(string(data)))
}

func TestDeleteFilesValidatesBeforeDeleting(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "dl")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(outDir, "song.oga")
	if err := os.WriteFile(file, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := DeleteFiles([]string{"dl/song.oga", "../outside"}, root, "dl")
	if err == nil {
		t.Fatal("expected invalid path error")
	}
	if _, statErr := os.Stat(file); statErr != nil {
		t.Fatalf("file should not have been deleted: %v", statErr)
	}

	if err := DeleteFiles([]string{"dl/song.oga"}, root, "dl"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(file); !os.IsNotExist(statErr) {
		t.Fatalf("file should have been deleted, stat error = %v", statErr)
	}
}
