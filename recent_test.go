package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeFFprobe writes a shell script that sleeps briefly and emits ffprobe-like
// JSON, recording each invocation so tests can count calls.
func fakeFFprobe(t *testing.T, sleep time.Duration) (cmd string, counterFile string) {
	t.Helper()
	dir := t.TempDir()
	counterFile = filepath.Join(dir, "count")
	script := filepath.Join(dir, "ffprobe")
	body := fmt.Sprintf(`#!/bin/sh
sleep %f
echo x >> %s
cat <<EOF
{"streams":[],"format":{"tags":{"title":"Title","artist":"Artist"}}}
EOF
`, sleep.Seconds(), counterFile)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, counterFile
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}

func TestGetRecentURLsParallelAndCached(t *testing.T) {
	webRoot := t.TempDir()
	outPath := "dl"
	dir := filepath.Join(webRoot, outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const n = 16
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("ytdl-%02d.oga", i)), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// JSON files and dotfiles must be ignored
	_ = os.WriteFile(filepath.Join(dir, "x.info.json"), []byte("{}"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".README"), []byte("x"), 0o644)

	cmd, counter := fakeFFprobe(t, 300*time.Millisecond)

	// Cold cache: files should be probed in parallel, not serially.
	start := time.Now()
	urls, err := GetRecentURLs(context.Background(), webRoot, outPath, cmd)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(urls) != n {
		t.Fatalf("expected %d urls, got %d", n, len(urls))
	}
	for _, u := range urls {
		if u.Title != "Title" || u.Artist != "Artist" {
			t.Fatalf("metadata not populated: %+v", u)
		}
	}
	// Serial would be n*300ms = 4.8s. Parallel (8 workers) is ~2 rounds = 600ms.
	if elapsed > 2*time.Second {
		t.Fatalf("cold path too slow: %s", elapsed)
	}
	coldCalls := countLines(t, counter)
	if coldCalls != n {
		t.Fatalf("expected %d ffprobe calls, got %d", n, coldCalls)
	}

	// Warm cache: no ffprobe invocations at all.
	start = time.Now()
	if _, err := GetRecentURLs(context.Background(), webRoot, outPath, cmd); err != nil {
		t.Fatal(err)
	}
	warmElapsed := time.Since(start)
	if warmElapsed > 200*time.Millisecond {
		t.Fatalf("warm path too slow: %s", warmElapsed)
	}
	if got := countLines(t, counter); got != coldCalls {
		t.Fatalf("cache miss: ffprobe called %d extra times", got-coldCalls)
	}

	// Modified file must be re-probed.
	time.Sleep(10 * time.Millisecond)
	target := filepath.Join(dir, "ytdl-00.oga")
	if err := os.WriteFile(target, []byte("newdata-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GetRecentURLs(context.Background(), webRoot, outPath, cmd); err != nil {
		t.Fatal(err)
	}
	if got := countLines(t, counter); got != coldCalls+1 {
		t.Fatalf("expected 1 re-probe after modify, got %d extra", got-coldCalls)
	}
}

func TestGetRecentURLsEmpty(t *testing.T) {
	webRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(webRoot, "dl"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, _ := fakeFFprobe(t, 0)
	urls, err := GetRecentURLs(context.Background(), webRoot, "dl", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if len(urls) != 0 {
		t.Fatalf("expected 0 urls, got %d", len(urls))
	}
}
