package ytworker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/porjo/ytdl-web/internal/jobs"
)

func TestMoveToOutputDoesNotOverwrite(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "dl")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	yt := &Download{webRoot: root, outPath: "dl"}

	jobDir := filepath.Join(outDir, ".tmp-job")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}

	firstSrc := filepath.Join(jobDir, "first.oga")
	if err := os.WriteFile(firstSrc, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	firstDst, err := yt.moveToOutput(firstSrc, "ytdl-artist-title", ".oga")
	if err != nil {
		t.Fatal(err)
	}

	secondSrc := filepath.Join(jobDir, "second.oga")
	if err := os.WriteFile(secondSrc, []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	secondDst, err := yt.moveToOutput(secondSrc, "ytdl-artist-title", ".oga")
	if err != nil {
		t.Fatal(err)
	}

	if firstDst == secondDst {
		t.Fatalf("expected distinct destinations, both were %q", firstDst)
	}
	gotFirst, err := os.ReadFile(firstDst)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotFirst) != "first" {
		t.Fatalf("first file was overwritten: %q", gotFirst)
	}
	gotSecond, err := os.ReadFile(secondDst)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotSecond) != "second" {
		t.Fatalf("second file contents = %q", gotSecond)
	}
}

func TestGetYTProgress(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		wantNil  bool
		wantPct  float32
		wantSize int64
	}{
		{
			name:     "normal",
			line:     "50 of 100 / 100 eta 10",
			wantPct:  50,
			wantSize: 100,
		},
		{
			name:     "estimate fallback",
			line:     "50 of NA / 100.5 eta 10",
			wantPct:  50,
			wantSize: 100,
		},
		{
			name:    "zero total",
			line:    "0 of 0 / 0 eta 0",
			wantNil: true,
		},
		{
			name:    "missing estimate",
			line:    "50 of NA / NA eta 10",
			wantNil: true,
		},
		{
			name:    "unrelated line",
			line:    "[download] Destination: file",
			wantNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := getYTProgress(tt.line)
			if tt.wantNil {
				if p != nil {
					t.Fatalf("getYTProgress(%q) = %+v, want nil", tt.line, p)
				}
				return
			}
			if p == nil {
				t.Fatalf("getYTProgress(%q) = nil", tt.line)
			}
			if p.Pct != tt.wantPct {
				t.Fatalf("Pct = %v, want %v", p.Pct, tt.wantPct)
			}
			if p.FileSize != tt.wantSize {
				t.Fatalf("FileSize = %d, want %d", p.FileSize, tt.wantSize)
			}
		})
	}
}

func TestWorkReportsCommandFailure(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "fake-ytdlp.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho boom >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dl, err := NewDownload(ctx, root, "dl", false, "sponsor", script, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	dl.Work(&jobs.Job{Payload: "https://example.com/video"})
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("failure took %v, expected prompt error", elapsed)
	}

	var gotErr bool
	for len(dl.OutCh) > 0 {
		msg := <-dl.OutCh
		if msg.Key == KeyError {
			gotErr = true
		}
	}
	if !gotErr {
		t.Fatal("expected an error message")
	}
}
