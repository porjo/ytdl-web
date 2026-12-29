package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/porjo/ytdl-web/internal/jobs"
	"github.com/porjo/ytdl-web/internal/util"
	"github.com/porjo/ytdl-web/internal/ytworker"
	sse "github.com/tmaxmax/go-sse"
)

const (
	MaxProcessTime = time.Second * 300
)

func denyHiddenPaths(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean("/" + r.URL.Path)
		for _, segment := range strings.Split(clean, "/") {
			if strings.HasPrefix(segment, ".") {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func main() {

	ytCmd := flag.String("cmd", "/usr/bin/yt-dlp", "path to yt-dlp")
	ffprobeCmd := flag.String("ffprobe", "/usr/bin/ffprobe", "path to ffprobe")
	sponsorBlock := flag.Bool("sponsorBlock", false, "enable SponsorBlock ad removal")
	sponsorBlockCats := flag.String("sponsorBlockCategories", "sponsor", "set SponsorBlock categories (comma separated)")
	webRoot := flag.String("webRoot", "html", "web root directory")
	outPath := flag.String("outPath", "dl", "where to store downloaded files (relative to web root)")
	maxProcessTime := flag.Duration("timeout", MaxProcessTime, "maximum processing time")
	expiry := flag.Duration("expiry", DefaultExpiry, "expire downloaded content")
	port := flag.Int("port", 8080, "listen on this port")
	debug := flag.Bool("debug", false, "debug logging")
	flag.Parse()

	// setup logging
	programLevel := new(slog.LevelVar) // Info by default
	so := &slog.HandlerOptions{Level: programLevel}
	if *debug {
		//so.AddSource = true
		programLevel.Set(slog.LevelDebug)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, so))
	slog.SetDefault(logger)

	outPathFull := filepath.Join(*webRoot, *outPath)

	slog.Info("starting ytdl-web...")
	slog.Info("set web root", "webroot", *webRoot)
	slog.Info("set process timeout", "timeout", *maxProcessTime)
	slog.Info("set output path", "output_path", outPathFull)
	slog.Info("set content expiry", "expiry", *expiry)

	err := mime.AddExtensionType(".oga", "audio/ogg")
	if err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(context.Background())

	dl, err := ytworker.NewDownload(ctx, *webRoot, *outPath, *sponsorBlock, *sponsorBlockCats, *ytCmd, *maxProcessTime)
	if err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
	dispatcher := jobs.NewDispatcher(dl, 10)
	go func() {
		slog.Info("starting job dispatcher")
		dispatcher.Start(ctx)
	}()

	s := &sse.Server{
		OnSession: func(w http.ResponseWriter, r *http.Request) (topics []string, accepted bool) {
			logger.Debug("sse session started", "remote_addr", r.RemoteAddr)

			// session ends when request ends
			go func() {
				<-r.Context().Done()
				logger.Debug("sse session ended", "remote_addr", r.RemoteAddr)
			}()

			// Send the response headers immediately so the browser's EventSource
			// fires onopen without waiting for the first published event.
			w.Header().Set("Content-Type", "text/event-stream")
			if f, ok := w.(interface{ Flush() error }); ok {
				if err := f.Flush(); err != nil {
					logger.Debug("sse header flush error", "error", err)
					return nil, false
				}
			} else if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}

			return []string{sse.DefaultTopic}, true
		},
	}

	pingType, err := sse.NewType("ping")
	if err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}

	go func() {
		defer logger.Debug("downloader outCh read loop, done")

		pingTick := time.NewTicker(5 * time.Second)

		lastInfo := time.Now()

		for {
			select {
			case <-ctx.Done():
				return
			case <-pingTick.C:

				slog.Debug("ping tick")

				sseM := &sse.Message{
					Type: pingType,
				}
				sseM.AppendData("ping")
				err = s.Publish(sseM)
				if err != nil {
					logger.Error("SSE publish error", "error", err)
					return
				}
			case m, open := <-dl.OutCh:
				if !open {
					return
				}

				// ratelimit info updates to prevent flooding client
				if m.Key == ytworker.KeyInfo {
					if time.Since(lastInfo) < time.Millisecond*500 {
						continue
					}
					lastInfo = time.Now()
				}

				sseM := &sse.Message{}
				j, _ := m.JSON()
				sseM.AppendData(string(j))

				if m.Key == ytworker.KeyCompleted {
					// on completion, also send recent URLs
					gruCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
					recentURLs, err := GetRecentURLs(gruCtx, *webRoot, *outPath, *ffprobeCmd)
					cancel()
					if err != nil {
						logger.Error("GetRecentURLS error", "error", err)
						continue
					}
					m := util.Msg{Key: "recent", Value: recentURLs}
					j, _ = m.JSON()
					logger.Debug("recent", "json", string(j))
					sseM.AppendData(string(j))
				}
				err = s.Publish(sseM)
				if err != nil {
					logger.Error("SSE publish error", "error", err)
					continue
				}
			}
		}
	}()

	dlh := &dlHandler{
		WebRoot:    *webRoot,
		OutPath:    *outPath,
		FFProbeCmd: *ffprobeCmd,
		Dispatcher: dispatcher,
		Downloader: dl,
		Logger:     logger,
		SSE:        s,
	}

	mux := http.NewServeMux()

	mux.Handle("/", denyHiddenPaths(http.FileServer(http.Dir(*webRoot))))

	mux.Handle("/sse", s)
	mux.Handle("/dl", dlh)
	mux.HandleFunc("/recent", func(w http.ResponseWriter, r *http.Request) {
		recentURLs, err := GetRecentURLs(r.Context(), *webRoot, *outPath, *ffprobeCmd)
		if err != nil {
			logger.Error("GetRecentURLS error", "error", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		slog.Debug("getting recent urls", "url_count", len(recentURLs))
		if recentURLs == nil {
			recentURLs = []recent{}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(recentURLs); err != nil {
			logger.Error("recent encode error", "error", err)
		}
	})

	slog.Info("starting cleanup routine...")
	go fileCleanup(filepath.Join(*webRoot, *outPath), *expiry)

	slog.Info("listening on port", "port", *port)

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", *port),
		ReadTimeout:  5 * time.Second,
		WriteTimeout: HTTPWriteTimeout,
		Handler:      mux,
	}
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)

	go func() {
		if err := srv.ListenAndServe(); err != nil {
			if !errors.Is(err, http.ErrServerClosed) {
				slog.Error("http server listen", "error", err)
			}
		}
	}()

	// Setting up signal capturing
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)

	// Waiting for SIGINT (kill -2)
	<-stop
	slog.Info("shutting down")
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := s.Shutdown(shutdownCtx); err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("SSE shutdown error", "error", err)
		}
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("http server shutdown", "error", err)
		}
	}

	// wait a bit for things to settle
	time.Sleep(time.Second)

	slog.Info("Exiting")
}
