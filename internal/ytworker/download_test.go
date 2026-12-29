package ytworker

import (
	"os"
	"path/filepath"
	"testing"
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
