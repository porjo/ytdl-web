package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/porjo/ytdl-web/internal/jobs"
	"github.com/porjo/ytdl-web/internal/ytworker"
	sse "github.com/tmaxmax/go-sse"
)

const (
	// FIXME: need a better way of detecting and timing out slow clients
	// http response deadline (slow reading clients)
	HTTPWriteTimeout = 1800 * time.Second

	// default content expiry in seconds
	DefaultExpiry = 24 * time.Hour
)

type Request struct {
	URL        string
	DeleteURLs []string `json:"delete_urls"`
}

type dlHandler struct {
	WebRoot    string
	OutPath    string
	FFProbeCmd string
	Dispatcher *jobs.Dispatcher
	Downloader *ytworker.Download

	Logger *slog.Logger

	SSE *sse.Server
}

func (dl *dlHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {

	logger := dl.Logger.With("dl", r.RemoteAddr)
	logger.Info("client connected")

	decoder := json.NewDecoder(r.Body)
	var req Request
	err := decoder.Decode(&req)
	if err != nil {
		err = fmt.Errorf("JSON decode error: %w", err)
		logger.Error("ServeHTTP JSON decode error", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		_, err = w.Write([]byte(err.Error()))
		if err != nil {
			logger.Error("ServeHTTP response write error", "error", err)
		}
		return
	}

	err = dl.msgHandler(r.Context(), req)
	if err != nil {
		logger.Error("msgHandler error", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		_, err = w.Write([]byte(err.Error()))
		if err != nil {
			logger.Error("ServeHTTP response write error", "error", err)
		}
		return
	}

	logger.Debug("serveHTTP end")
}

func (dl *dlHandler) msgHandler(ctx context.Context, req Request) error {

	if req.URL == "" && len(req.DeleteURLs) == 0 {
		return fmt.Errorf("unknown parameters")
	}

	if len(req.DeleteURLs) > 0 {
		err := DeleteFiles(req.DeleteURLs, dl.WebRoot, dl.OutPath)
		if err != nil {
			return err
		}
	} else if req.URL != "" {
		job := &jobs.Job{Payload: req.URL}
		dl.Dispatcher.Enqueue(job)
	}

	return nil
}

func toHTTPError(err error) (msg string, httpStatus int) {
	if errors.Is(err, fs.ErrNotExist) {
		return "404 page not found", http.StatusNotFound
	}
	if errors.Is(err, fs.ErrPermission) {
		return "403 Forbidden", http.StatusForbidden
	}
	// Default:
	return "500 Internal Server Error", http.StatusInternalServerError
}
