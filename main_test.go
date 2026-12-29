package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDenyHiddenPaths(t *testing.T) {
	handler := denyHiddenPaths(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	tests := []struct {
		path       string
		wantStatus int
	}{
		{path: "/", wantStatus: http.StatusOK},
		{path: "/dl/song.oga", wantStatus: http.StatusOK},
		{path: "/dl/.tmp-123/song.oga", wantStatus: http.StatusNotFound},
		{path: "/.git/config", wantStatus: http.StatusNotFound},
	}

	for _, tt := range tests {
		req := httptest.NewRequest(http.MethodGet, tt.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tt.wantStatus {
			t.Errorf("GET %s status = %d, want %d", tt.path, rec.Code, tt.wantStatus)
		}
	}
}
