package command

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRunCommandChSuccess(t *testing.T) {
	outCh, doneCh, err := RunCommandCh(context.Background(), "sh", "-c", "printf 'one\\ntwo\\n'")
	if err != nil {
		t.Fatal(err)
	}

	var lines []string
	for line := range outCh {
		lines = append(lines, strings.TrimSpace(line))
	}
	if err := <-doneCh; err != nil {
		t.Fatalf("command error: %v", err)
	}
	if got := strings.Join(lines, ","); got != "one,two" {
		t.Fatalf("output = %q, want one,two", got)
	}
}

func TestRunCommandChReportsFailure(t *testing.T) {
	outCh, doneCh, err := RunCommandCh(context.Background(), "sh", "-c", "echo boom >&2; exit 3")
	if err != nil {
		t.Fatal(err)
	}

	var lines []string
	for line := range outCh {
		lines = append(lines, strings.TrimSpace(line))
	}
	if err := <-doneCh; err == nil {
		t.Fatal("expected command failure")
	}
	if got := strings.Join(lines, ","); got != "boom" {
		t.Fatalf("output = %q, want boom", got)
	}
}

func TestRunCommandChCancelsProcessGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	outCh, doneCh, err := RunCommandCh(ctx, "sh", "-c", "sleep 10 & wait")
	if err != nil {
		t.Fatal(err)
	}
	for range outCh {
	}
	if err := <-doneCh; err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("command took %v to terminate after timeout", elapsed)
	}
}

func TestRunCommandChStreamsAllOutput(t *testing.T) {
	outCh, doneCh, err := RunCommandCh(context.Background(), "sh", "-c", "seq 1 250")
	if err != nil {
		t.Fatal(err)
	}

	count := 0
	for range outCh {
		count++
	}
	if err := <-doneCh; err != nil {
		t.Fatal(err)
	}
	if count != 250 {
		t.Fatalf("got %d lines, want 250", count)
	}
}

func TestRunCommandChStartError(t *testing.T) {
	if _, _, err := RunCommandCh(context.Background(), "/nonexistent/yt-dlp"); err == nil {
		t.Fatal("expected start error")
	}
}
