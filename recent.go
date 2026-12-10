package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	cleanupInterval = 30 * time.Second

	// maximum number of ffprobe processes to run concurrently
	probeWorkers = 8
)

type recent struct {
	URL    string
	Title  string
	Artist string
	//Description string
	Timestamp time.Time
}

// probeCache caches the result of running ffprobe on a file, keyed by path.
// The cached value is only used while the file's size and mod time are unchanged,
// so a file that is overwritten is re-probed.
type probeCache struct {
	sync.Mutex
	entries map[string]probeEntry
}

type probeEntry struct {
	title   string
	artist  string
	size    int64
	modTime time.Time
}

var recentCache = &probeCache{entries: make(map[string]probeEntry)}

// lookup returns a cached title/artist for the file, if the cache entry is
// still valid for the given size and mod time.
func (c *probeCache) lookup(path string, size int64, modTime time.Time) (title, artist string, ok bool) {
	c.Lock()
	defer c.Unlock()
	e, ok := c.entries[path]
	if !ok || e.size != size || !e.modTime.Equal(modTime) {
		return "", "", false
	}
	return e.title, e.artist, true
}

func (c *probeCache) store(path string, size int64, modTime time.Time, title, artist string) {
	c.Lock()
	defer c.Unlock()
	c.entries[path] = probeEntry{title: title, artist: artist, size: size, modTime: modTime}
}

// prune removes cache entries for files that no longer exist.
func (c *probeCache) prune(keep map[string]struct{}) {
	c.Lock()
	defer c.Unlock()
	for path := range c.entries {
		if _, ok := keep[path]; !ok {
			delete(c.entries, path)
		}
	}
}

func GetRecentURLs(ctx context.Context, webRoot, outPath string, ffProbeCmd string) ([]recent, error) {
	files, err := os.ReadDir(filepath.Join(webRoot, outPath))
	if err != nil {
		return nil, err
	}

	// Collect the candidate files first. Files whose metadata is already cached
	// are resolved immediately; the rest are probed in parallel below.
	recentURLs := make([]recent, 0, len(files))
	type pending struct {
		idx   int
		path  string
		size  int64
		modTi time.Time
	}
	var toProbe []pending
	seen := make(map[string]struct{}, len(files))

	for _, file := range files {
		if file.IsDir() || file.Name() == ".README" || strings.HasSuffix(file.Name(), ".json") {
			continue
		}

		fullPath := filepath.Join(webRoot, outPath, file.Name())
		seen[fullPath] = struct{}{}

		i, err := file.Info()
		if err != nil {
			slog.Info(err.Error())
			continue
		}

		r := recent{
			URL:       filepath.Join(outPath, file.Name()),
			Timestamp: i.ModTime(),
		}

		if title, artist, ok := recentCache.lookup(fullPath, i.Size(), i.ModTime()); ok {
			r.Title, r.Artist = title, artist
			recentURLs = append(recentURLs, r)
			continue
		}

		recentURLs = append(recentURLs, r)
		toProbe = append(toProbe, pending{
			idx:   len(recentURLs) - 1,
			path:  fullPath,
			size:  i.Size(),
			modTi: i.ModTime(),
		})
	}

	// Probe uncached files with a bounded worker pool so a cold cache costs
	// roughly one ffprobe invocation rather than one per file in series.
	if len(toProbe) > 0 {
		var mu sync.Mutex
		var wg sync.WaitGroup

		jobs := make(chan pending)
		workers := probeWorkers
		if len(toProbe) < workers {
			workers = len(toProbe)
		}

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for p := range jobs {
					ff, err := runFFprobe(ctx, ffProbeCmd, p.path)
					if err != nil {
						if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
							slog.Error("ffprobe ran too long and was cancelled", "error", err)
						} else {
							slog.Error("ffprobe error", "error", err)
						}
						continue
					}
					title, artist, _ := titleArtistDescription(ff)
					recentCache.store(p.path, p.size, p.modTi, title, artist)

					mu.Lock()
					recentURLs[p.idx].Title = title
					recentURLs[p.idx].Artist = artist
					mu.Unlock()
				}
			}()
		}

		for _, p := range toProbe {
			select {
			case <-ctx.Done():
				close(jobs)
				wg.Wait()
				return recentURLs, ctx.Err()
			case jobs <- p:
			}
		}
		close(jobs)
		wg.Wait()
	}

	recentCache.prune(seen)

	return recentURLs, nil
}

func DeleteFiles(urls []string, webRoot string) error {

	for _, u := range urls {
		path := filepath.Join(webRoot, u)
		if err := os.Remove(path); err != nil {
			return err
		}
		slog.Info("file removed", "file", path)
	}
	return nil
}

func fileCleanup(outPath string, expiry time.Duration) {
	visit := func(path string, f os.FileInfo, err error) error {

		if err != nil {
			return err
		}

		if f.IsDir() || strings.HasPrefix(f.Name(), ".") {
			return nil
		}

		// if last modification time is prior to expiry time,
		// then delete the file
		if time.Since(f.ModTime()) > expiry {
			if err := os.Remove(path); err != nil {
				return err
			}
			slog.Info("old file removed", "file", path)
		}
		return nil
	}

	tickChan := time.NewTicker(cleanupInterval)

	for range tickChan.C {
		err := filepath.Walk(outPath, visit)
		if err != nil {
			slog.Error("file cleanup error", "error", err)
		}
	}
}
