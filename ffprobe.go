package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/porjo/ytdl-web/internal/command"
)

type ffprobeTags struct {
	Title       string
	Artist      string
	Show        string
	Description string
}

type ffprobe struct {
	Streams []struct {
		Tags ffprobeTags
	}
	Format struct {
		Tags ffprobeTags
	}
}

func runFFprobe(ctx context.Context, ffprobeCmd, filename string) (*ffprobe, error) {
	args := []string{"-i", filename,
		"-print_format", "json",
		"-v", "quiet",
		"-show_streams",
		"-show_format",
	}
	//	fmt.Printf("ffprobe cmd %s, filename %s, args %v\n", ffprobeCmd, filename, args)
	out, err := command.RunCommand(ctx, ffprobeCmd, args...)
	if err != nil {
		return nil, fmt.Errorf("error running ffprobe: '%w'", err)
	}

	ff := &ffprobe{}
	err = json.Unmarshal(out, ff)
	if err != nil {
		return nil, err
	}

	return ff, nil
}

func titleArtistDescription(ff *ffprobe) (title, artist, description string) {
	title = ff.Format.Tags.Title
	artist = ff.Format.Tags.Artist
	description = ff.Format.Tags.Description

	for _, stream := range ff.Streams {
		if title == "" {
			title = stream.Tags.Title
		}
		if artist == "" {
			artist = stream.Tags.Artist
			if artist == "" {
				artist = stream.Tags.Show
			}
		}
		if description == "" {
			description = stream.Tags.Description
		}
		if title != "" && artist != "" && description != "" {
			break
		}
	}
	if title == "" {
		title = "unknown title"
	}
	if artist == "" {
		artist = "unknown artist"
	}
	return
}
