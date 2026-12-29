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
	"syscall"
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

func writeDeadlineMiddleware(next http.Handler, timeout time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sse" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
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

	signalCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(signalCtx)
	defer cancel()

	dl, err := ytworker.NewDownload(ctx, *webRoot, *outPath, *sponsorBlock, *sponsorBlockCats, *ytCmd, *maxProcessTime)
	if err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
	recentStore := NewRecentStore(*ffprobeCmd)
	dispatcher := jobs.NewDispatcher(dl, 10, 20)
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
		defer pingTick.Stop()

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
				if err := s.Publish(sseM); err != nil {
					logger.Error("SSE publish error", "error", err)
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

				j, err := m.JSON()
				if err != nil {
					logger.Error("SSE message marshal error", "key", m.Key, "error", err)
					continue
				}
				sseM := &sse.Message{}
				sseM.AppendData(string(j))
				if err := s.Publish(sseM); err != nil {
					logger.Error("SSE publish error", "error", err)
				}

				if m.Key == ytworker.KeyCompleted {
					// On completion, also send recent URLs. The completion
					// event has already been published, so a recent-list
					// failure cannot leave the client waiting forever.
					gruCtx, cancelRecent := context.WithTimeout(ctx, 10*time.Second)
					recentURLs, err := recentStore.Get(gruCtx, *webRoot, *outPath)
					cancelRecent()
					if err != nil {
						logger.Error("GetRecentURLs error", "error", err)
						continue
					}
					recentMsg := util.Msg{Key: "recent", Value: recentURLs}
					j, err := recentMsg.JSON()
					if err != nil {
						logger.Error("recent message marshal error", "error", err)
						continue
					}
					logger.Debug("recent", "json", string(j))
					recentSSE := &sse.Message{}
					recentSSE.AppendData(string(j))
					if err := s.Publish(recentSSE); err != nil {
						logger.Error("SSE publish error", "error", err)
					}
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
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		recentURLs, err := recentStore.Get(r.Context(), *webRoot, *outPath)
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
	go fileCleanup(ctx, filepath.Join(*webRoot, *outPath), *expiry)

	slog.Info("listening on port", "port", *port)

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", *port),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		IdleTimeout:       60 * time.Second,
		// Write deadlines are set per request below so SSE streams are not
		// terminated by a global timeout.
		Handler: writeDeadlineMiddleware(mux, HTTPWriteTimeout),
	}
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)

	serverErr := make(chan error, 1)
	go func() {
		serverErr <- srv.ListenAndServe()
	}()

	exitCode := 0
	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server listen", "error", err)
			exitCode = 1
		}
		cancel()
	}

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

	select {
	case <-dispatcher.Done():
	case <-shutdownCtx.Done():
		slog.Error("timed out waiting for dispatcher")
	}

	slog.Info("Exiting")
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}
