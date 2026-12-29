package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/porjo/ytdl-web/internal/jobs"
)

func testHandler() *dlHandler {
	return &dlHandler{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestServeHTTPRejectsBadRequests(t *testing.T) {
	tests := []struct {
		name        string
		method      string
		contentType string
		body        string
		wantStatus  int
	}{
		{
			name:        "wrong method",
			method:      http.MethodGet,
			contentType: "application/json",
			body:        `{}`,
			wantStatus:  http.StatusMethodNotAllowed,
		},
		{
			name:        "wrong content type",
			method:      http.MethodPost,
			contentType: "text/plain",
			body:        `{"url":"https://example.com"}`,
			wantStatus:  http.StatusUnsupportedMediaType,
		},
		{
			name:        "invalid json",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "trailing json",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"url":"https://example.com"} {}`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "unknown field",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"url":"https://example.com","extra":true}`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "missing parameters",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{}`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "option injection URL",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"url":"--exec=id"}`,
			wantStatus:  http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/dl", strings.NewReader(tt.body))
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			rec := httptest.NewRecorder()

			testHandler().ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %q", rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

type noopWorker struct{}

func (noopWorker) Work(*jobs.Job) {}

func TestServeHTTPReturnsTooManyRequestsWhenQueueFull(t *testing.T) {
	dispatcher := jobs.NewDispatcher(noopWorker{}, 1, 1)
	if err := dispatcher.Enqueue(context.Background(), &jobs.Job{Payload: "https://example.com/one"}); err != nil {
		t.Fatal(err)
	}

	handler := testHandler()
	handler.Dispatcher = dispatcher
	req := httptest.NewRequest(http.MethodPost, "/dl", strings.NewReader(`{"url":"https://example.com/two"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d; body = %q", rec.Code, http.StatusTooManyRequests, rec.Body.String())
	}
}
