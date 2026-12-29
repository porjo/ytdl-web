package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/porjo/ytdl-web/internal/jobs"
	"github.com/porjo/ytdl-web/internal/ytworker"
	sse "github.com/tmaxmax/go-sse"
)

const (
	// HTTP response deadline for non-SSE responses (slow reading clients)
	HTTPWriteTimeout = 1800 * time.Second

	// default content expiry in seconds
	DefaultExpiry = 24 * time.Hour

	maxRequestBodyBytes = 1 << 20
)

var errInvalidRequest = errors.New("invalid request")

type Request struct {
	URL        string   `json:"url"`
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

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req Request
	if err := decoder.Decode(&req); err != nil {
		logger.Error("ServeHTTP JSON decode error", "error", err)
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON request", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		logger.Error("ServeHTTP trailing JSON data")
		http.Error(w, "invalid JSON request", http.StatusBadRequest)
		return
	}

	if err := dl.msgHandler(r.Context(), req); err != nil {
		logger.Error("msgHandler error", "error", err)
		status := http.StatusInternalServerError
		message := "request failed"
		switch {
		case errors.Is(err, errInvalidRequest):
			status = http.StatusBadRequest
			message = err.Error()
		case errors.Is(err, jobs.ErrQueueFull):
			status = http.StatusTooManyRequests
			message = "job queue is full, try again later"
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			status = http.StatusServiceUnavailable
			message = "request cancelled"
		}
		http.Error(w, message, status)
		return
	}

	logger.Debug("serveHTTP end")
}

func (dl *dlHandler) msgHandler(ctx context.Context, req Request) error {

	if req.URL == "" && len(req.DeleteURLs) == 0 {
		return fmt.Errorf("%w: URL or delete_urls is required", errInvalidRequest)
	}

	if len(req.DeleteURLs) > 0 {
		err := DeleteFiles(req.DeleteURLs, dl.WebRoot, dl.OutPath)
		if err != nil {
			return err
		}
	} else if req.URL != "" {
		u, err := ytworker.ValidateURL(req.URL)
		if err != nil {
			return fmt.Errorf("%w: %v", errInvalidRequest, err)
		}
		job := &jobs.Job{Payload: u.String()}
		if err := dl.Dispatcher.Enqueue(ctx, job); err != nil {
			return err
		}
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
