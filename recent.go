package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	cleanupInterval    = 30 * time.Second
	ffprobeTimeout     = 5 * time.Second
	ffprobeConcurrency = 4
)

var mediaExtensions = map[string]struct{}{
	".aac":  {},
	".flac": {},
	".m4a":  {},
	".mkv":  {},
	".mov":  {},
	".mp3":  {},
	".mp4":  {},
	".oga":  {},
	".ogg":  {},
	".opus": {},
	".wav":  {},
	".webm": {},
}

type recent struct {
	URL    string
	Title  string
	Artist string
	//Description string
	Timestamp time.Time
}

type cachedRecent struct {
	size    int64
	modTime time.Time
	title   string
	artist  string
}

// RecentStore probes media files for metadata and caches the result until the
// file's size or modification time changes.
type RecentStore struct {
	ffprobeCmd string

	scanMu sync.Mutex
	mu     sync.Mutex
	cache  map[string]cachedRecent
}

func NewRecentStore(ffprobeCmd string) *RecentStore {
	return &RecentStore{
		ffprobeCmd: ffprobeCmd,
		cache:      make(map[string]cachedRecent),
	}
}

func (s *RecentStore) Get(ctx context.Context, webRoot, outPath string) ([]recent, error) {
	// Serialize scans so concurrent requests do not run duplicate ffprobe jobs.
	s.scanMu.Lock()
	defer s.scanMu.Unlock()

	dir := filepath.Join(webRoot, outPath)
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	type candidate struct {
		name    string
		full    string
		url     string
		size    int64
		modTime time.Time
		cached  *cachedRecent
	}

	var candidates []candidate
	for _, file := range files {
		if file.IsDir() || strings.HasPrefix(file.Name(), ".") || strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		if _, ok := mediaExtensions[strings.ToLower(filepath.Ext(file.Name()))]; !ok {
			continue
		}
		info, err := file.Info()
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Debug("recent file stat error", "file", file.Name(), "error", err)
			}
			continue
		}
		full := filepath.Join(dir, file.Name())
		c := candidate{
			name:    file.Name(),
			full:    full,
			url:     filepath.Join(outPath, file.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
		}
		s.mu.Lock()
		if entry, ok := s.cache[full]; ok && entry.size == c.size && entry.modTime.Equal(c.modTime) {
			entryCopy := entry
			c.cached = &entryCopy
		}
		s.mu.Unlock()
		candidates = append(candidates, c)
	}

	results := make([]recent, len(candidates))
	valid := make([]bool, len(candidates))
	sem := make(chan struct{}, ffprobeConcurrency)
	var wg sync.WaitGroup

	for i := range candidates {
		c := &candidates[i]
		if c.cached != nil {
			results[i] = recent{
				URL:       c.url,
				Title:     c.cached.title,
				Artist:    c.cached.artist,
				Timestamp: c.modTime,
			}
			valid[i] = true
			continue
		}

		wg.Add(1)
		go func(i int, c candidate) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			probeCtx, cancel := context.WithTimeout(ctx, ffprobeTimeout)
			defer cancel()
			ff, err := runFFprobe(probeCtx, s.ffprobeCmd, c.full)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					slog.Error("ffprobe ran too long and was cancelled", "file", c.name, "error", err)
				} else if ctx.Err() == nil {
					slog.Error("ffprobe error", "file", c.name, "error", err)
				}
				return
			}
			title, artist, _ := titleArtistDescription(ff)
			s.mu.Lock()
			s.cache[c.full] = cachedRecent{
				size:    c.size,
				modTime: c.modTime,
				title:   title,
				artist:  artist,
			}
			s.mu.Unlock()
			results[i] = recent{
				URL:       c.url,
				Title:     title,
				Artist:    artist,
				Timestamp: c.modTime,
			}
			valid[i] = true
		}(i, *c)
	}
	wg.Wait()

	// Drop cache entries for files that no longer exist.
	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		seen[c.full] = struct{}{}
	}
	s.mu.Lock()
	for path := range s.cache {
		if _, ok := seen[path]; !ok {
			delete(s.cache, path)
		}
	}
	s.mu.Unlock()

	recentURLs := make([]recent, 0, len(candidates))
	for i, ok := range valid {
		if ok {
			recentURLs = append(recentURLs, results[i])
		}
	}
	sort.Slice(recentURLs, func(i, j int) bool {
		return recentURLs[i].Timestamp.After(recentURLs[j].Timestamp)
	})
	return recentURLs, nil
}

func DeleteFiles(urls []string, webRoot, outPath string) error {
	baseDir := filepath.Join(webRoot, outPath)
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return err
	}
	defer root.Close()

	// Validate every path before deleting anything.
	relPaths := make([]string, 0, len(urls))
	for _, u := range urls {
		fullPath := filepath.Join(webRoot, u)
		rel, err := filepath.Rel(baseDir, fullPath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%w: invalid file path: %q", errInvalidRequest, u)
		}
		relPaths = append(relPaths, rel)
	}

	for i, rel := range relPaths {
		if err := root.Remove(rel); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("remove %q: %w", urls[i], err)
		}
		slog.Info("file removed", "file", filepath.Join(baseDir, rel))
	}
	return nil
}

func fileCleanup(ctx context.Context, outPath string, expiry time.Duration) {
	visit := func(path string, f os.FileInfo, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}

		if strings.HasPrefix(f.Name(), ".") {
			if f.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if f.IsDir() {
			return nil
		}

		// if last modification time is prior to expiry time,
		// then delete the file
		if time.Since(f.ModTime()) > expiry {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			slog.Info("old file removed", "file", path)
		}
		return nil
	}

	tickChan := time.NewTicker(cleanupInterval)
	defer tickChan.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-tickChan.C:
			err := filepath.Walk(outPath, visit)
			if err != nil {
				slog.Error("file cleanup error", "error", err)
			}
		}
	}
}
