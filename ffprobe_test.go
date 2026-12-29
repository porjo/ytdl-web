package main

import "testing"

func TestTitleArtistDescriptionFallsBackPerField(t *testing.T) {
	var ff ffprobe
	ff.Format.Tags.Title = "Format Title"
	ff.Streams = append(ff.Streams, struct {
		Tags ffprobeTags
	}{Tags: ffprobeTags{Artist: "Stream Artist"}})

	title, artist, _ := titleArtistDescription(&ff)
	if title != "Format Title" {
		t.Fatalf("title = %q, want Format Title", title)
	}
	if artist != "Stream Artist" {
		t.Fatalf("artist = %q, want Stream Artist", artist)
	}
}

func TestTitleArtistDescriptionUsesShowFallback(t *testing.T) {
	var ff ffprobe
	ff.Streams = append(ff.Streams, struct {
		Tags ffprobeTags
	}{Tags: ffprobeTags{Title: "Episode", Show: "Show Name"}})

	title, artist, _ := titleArtistDescription(&ff)
	if title != "Episode" {
		t.Fatalf("title = %q, want Episode", title)
	}
	if artist != "Show Name" {
		t.Fatalf("artist = %q, want Show Name", artist)
	}
}
