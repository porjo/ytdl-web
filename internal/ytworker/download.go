package ytworker

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/porjo/ytdl-web/internal/command"
	"github.com/porjo/ytdl-web/internal/jobs"
	"github.com/porjo/ytdl-web/internal/util"
)

const (
	DefaultMaxProcessTime = 5 * time.Minute

	MaxFileSize = 1 << 20 * 500 // 500 MiB

	YtdlpSocketTimeoutSec = 10

	KeyCompleted  = "completed"
	KeyUnknown    = "unknown"
	KeyInfo       = "info"
	KeyError      = "error"
	KeyLinkStream = "link_stream"
)

var (
	// capture progress output e.g '100 of 10000000 / 10000000 eta 30'
	ytProgressRe = regexp.MustCompile(`([\d]+) of ([\dNA]+) / ([\d.NA]+) eta ([\d]+)`)

	// filename sanitization
	// swap specific special characters
	filenameReplacer = strings.NewReplacer(
		"(", "_", ")", "_", "&", "+", "—", "-", "~", "-", "¿", "_", "'", "", "±", "+", "/", "-", "\\", "-", "ß", "ss",
		"!", "_", "^", "_", "$", "_", "%", "_", "@", "_", "¯", "-", "`", "_", "#", "", "¡", "_", "ñ", "n", "Ñ", "N",
		"é", "e", "è", "e", "ê", "e", "ë", "e", "É", "E", "È", "E", "Ê", "E", "Ë", "E",
		"à", "a", "â", "a", "ä", "a", "á", "a", "À", "A", "Â", "A", "Ä", "A", "Á", "A",
		"ò", "o", "ô", "o", "ö", "o", "ó", "o", "Ò", "O", "Ô", "O", "Ö", "O", "Ó", "O",
		"ì", "i", "î", "i", "ï", "i", "í", "i", "Ì", "I", "Î", "I", "Ï", "I", "Í", "I",
		"ù", "u", "û", "u", "ü", "u", "ú", "u", "Ù", "U", "Û", "U", "Ü", "U", "Ú", "U",
		"|", "_",
	)

	// remove all remaining non-allowed characters
	filenameRegexp = regexp.MustCompile("[^0-9A-Za-z_ +,-]+")
)

type YTInfo struct {
	Title   string
	Channel string
	Series  string
	//Description          string
	FileSize             int64
	Extension            string        `json:"ext"`
	SponsorBlockChapters []interface{} `json:"sponsorblock_chapters"`
}
type Info struct {
	Id     int64
	Title  string
	Artist string
	//Description  string
	FileSize     int64
	Extension    string
	DownloadURL  string
	SponsorBlock bool

	Progress Progress
}

type Progress struct {
	Pct      float32
	FileSize int64
	ETA      string
}
type Misc struct {
	Id  int64
	Msg string
}

type Download struct {
	finalizeMu sync.Mutex

	OutCh chan util.Msg

	maxProcessTime time.Duration

	webRoot          string
	outPath          string
	sponsorBlock     bool
	sponsorBlockCats string
	ytCmd            string

	ctx context.Context
}

func NewDownload(ctx context.Context, webroot, outPath string, sponsorBlock bool, sponsorBlockCats string, ytCmd string, maxProcessTime time.Duration) (*Download, error) {

	outPathFull := filepath.Join(webroot, outPath)

	// create output path if necessary
	if err := os.MkdirAll(outPathFull, 0o755); err != nil {
		return nil, err
	}

	if maxProcessTime < time.Second*30 {
		maxProcessTime = DefaultMaxProcessTime
	}

	dl := &Download{
		maxProcessTime:   maxProcessTime,
		outPath:          outPath,
		webRoot:          webroot,
		sponsorBlock:     sponsorBlock,
		sponsorBlockCats: sponsorBlockCats,
		ytCmd:            ytCmd,
		ctx:              ctx,
	}
	dl.OutCh = make(chan util.Msg, 10)

	return dl, nil
}

// Work is called by [jobs.Dispatcher] for each job in the queue.
func (yt *Download) Work(j *jobs.Job) {

	id := time.Now().UnixMicro()

	ctx, cancel := context.WithTimeout(yt.ctx, yt.maxProcessTime)
	defer cancel()

	url, err := ValidateURL(j.Payload)
	if err != nil {
		slog.Error("invalid job URL", "url", j.Payload, "error", err)
		yt.emitFinal(util.Msg{Key: KeyError, Value: Misc{Id: id, Msg: err.Error()}})
		return
	}

	if err := yt.download(ctx, id, yt.OutCh, url); err != nil {
		slog.Error("download() error", "error", err)
		yt.emitFinal(util.Msg{Key: KeyError, Value: Misc{Id: id, Msg: err.Error()}})
	}
}

// emitFinal delivers a terminal message even if the job context has expired.
func (yt *Download) emitFinal(m util.Msg) {
	select {
	case yt.OutCh <- m:
	case <-yt.ctx.Done():
	case <-time.After(5 * time.Second):
		slog.Warn("timed out sending job result")
	}
}

func sendMsg(ctx context.Context, ch chan<- util.Msg, m util.Msg) error {
	select {
	case ch <- m:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (yt *Download) download(ctx context.Context, id int64, outCh chan<- util.Msg, url *url.URL) error {

	// Each job gets a private temporary directory on the same filesystem as
	// the output directory, so concurrent or repeated downloads cannot collide.
	jobDir, err := os.MkdirTemp(filepath.Join(yt.webRoot, yt.outPath), ".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(jobDir)

	// filename is md5 sum of URL
	urlSum := md5.Sum([]byte(url.String()))
	diskFileNameTmp := filepath.Join(jobDir, "ytdl-"+fmt.Sprintf("%x", urlSum))

	slog.Info("Fetching url", "url", url.String())
	args := []string{
		"--write-info-json",
		"--max-filesize", fmt.Sprintf("%d", int(MaxFileSize)),

		// output progress bar as newlines
		"--newline",
		"--progress-template", "%(progress.downloaded_bytes)s of %(progress.total_bytes)s / %(progress.total_bytes_estimate)s eta %(progress.eta)s",

		// Do not use the Last-modified header to set the file modification time
		"--no-mtime",

		"--socket-timeout", fmt.Sprintf("%d", YtdlpSocketTimeoutSec),
		"--no-playlist",
		"-o", diskFileNameTmp + ".%(ext)s",
		"--embed-metadata",

		// extract audio
		"-x",
		// print final output filename (after postprocessing etc)
		"--print-to-file", "after_move:filepath", diskFileNameTmp + ".ext",

		// proto:dash is needed for fast Youtube downloads
		// sort by size, bitrate in ascending order
		//"-S", "proto:dash,+size,+br",

		// Faster youtube downloads: this combined with -S proto:dash ensures that we get dash https://github.com/yt-dlp/yt-dlp/issues/7417
		//"--extractor-args", "youtube:formats=duplicate",

		// prefer best audio-only format, otherwise fallback to best any format
		"-f", "bestaudio/best",
	}

	if yt.sponsorBlock {
		args = append(args, []string{
			"--sponsorblock-remove", yt.sponsorBlockCats,
		}...)
	}
	// End option parsing before passing the user-supplied URL.
	args = append(args, "--", url.String())

	slog.Info("Running command", "command", append([]string{yt.ytCmd}, args...))
	cmdOutCh, cmdDoneCh, err := command.RunCommandCh(ctx, yt.ytCmd, args...)
	if err != nil {
		return fmt.Errorf("unable to start yt-dlp: %w", err)
	}

	infoFileName := diskFileNameTmp + ".info.json"

	infoCheck := func() error {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		count := 0
		cmdOut := cmdOutCh
		cmdDone := cmdDoneCh
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case line, ok := <-cmdOut:
				if !ok {
					cmdOut = nil
					continue
				}
				m := util.Msg{Key: KeyUnknown, Value: Misc{Id: id, Msg: line}}
				if err := sendMsg(ctx, outCh, m); err != nil {
					return err
				}
			case cmdErr, ok := <-cmdDone:
				if !ok {
					cmdDone = nil
					continue
				}
				if cmdErr != nil {
					return fmt.Errorf("yt-dlp failed: %w", cmdErr)
				}
				if _, err := os.Stat(infoFileName); err == nil {
					return nil
				}
				return fmt.Errorf("yt-dlp exited before writing info file")
			case <-ticker.C:
				_, err := os.Stat(infoFileName)
				if err == nil {
					return nil
				} else if !os.IsNotExist(err) {
					return err
				}
				if count > 40 {
					return fmt.Errorf("waited too long for info file")
				}
				count++
			}
		}
	}

	if err := infoCheck(); err != nil {
		return err
	}

	raw, err := os.ReadFile(infoFileName)
	if err != nil {
		return fmt.Errorf("info file read error: %w", err)
	}

	var ytInfo YTInfo
	if err := json.Unmarshal(raw, &ytInfo); err != nil {
		return fmt.Errorf("info file json unmarshal error: %w", err)
	}

	var info Info
	info.Id = id
	info.Title = ytInfo.Title
	info.Artist = ytInfo.Channel
	if info.Artist == "" {
		info.Artist = ytInfo.Series
	}
	// description is mostly ads!
	//info.Description = ytInfo.Description
	info.FileSize = ytInfo.FileSize
	info.Extension = ytInfo.Extension
	info.SponsorBlock = len(ytInfo.SponsorBlockChapters) > 0

	if info.FileSize > MaxFileSize {
		return fmt.Errorf("filesize %d too large", info.FileSize)
	}

	if err := sendMsg(ctx, outCh, util.Msg{Key: KeyInfo, Value: info}); err != nil {
		return err
	}

	outChOpen := true
	doneOpen := true
	var waitErr error
	for outChOpen || doneOpen {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case cmdErr, open := <-cmdDoneCh:
			if !open {
				doneOpen = false
				cmdDoneCh = nil
				continue
			}
			waitErr = cmdErr
		case line, open := <-cmdOutCh:
			if !open {
				outChOpen = false
				cmdOutCh = nil
				continue
			}

			p := getYTProgress(line)
			var m util.Msg
			if p != nil {
				m = util.Msg{
					Key: KeyInfo,
					Value: Info{
						Id:       id,
						Artist:   info.Artist,
						Title:    info.Title,
						FileSize: info.FileSize,
						Progress: *p,
					},
				}
			} else {
				m = util.Msg{Key: KeyUnknown, Value: Misc{Id: id, Msg: line}}
			}
			if err := sendMsg(ctx, outCh, m); err != nil {
				return err
			}
		}
	}

	if waitErr != nil {
		return fmt.Errorf("yt-dlp failed: %w", waitErr)
	}

	// yt-dlp writes its final output filename to a temporary file. Read that back.
	diskFileNameTmp2b, err := os.ReadFile(diskFileNameTmp + ".ext")
	if err != nil {
		return err
	}
	diskFileNameTmp2 := strings.TrimSpace(string(diskFileNameTmp2b))
	// read the first line
	idx := bytes.Index(diskFileNameTmp2b, []byte{'\n'})
	if idx > 0 {
		diskFileNameTmp2 = string(diskFileNameTmp2b[:idx])
	}

	if info.Title == "" {
		info.Title = "unknown"
	}

	if info.Artist == "" {
		info.Artist = "unknown"
	}
	// swap specific special characters
	sanitizedTitle := filenameReplacer.Replace(info.Artist + "-" + info.Title)
	// remove all remaining non-allowed characters
	sanitizedTitle = filenameRegexp.ReplaceAllString(sanitizedTitle, "")
	sanitizedTitle = strings.Join(strings.Fields(sanitizedTitle), " ") // remove double spaces
	sanitizedTitle = "ytdl-" + sanitizedTitle
	// check maximum filename length
	// 255 is common max length, but 100 is enough
	if len(sanitizedTitle) > 100 {
		sanitizedTitle = sanitizedTitle[:100]
	}

	ext := path.Ext(diskFileNameTmp2)
	// rename .opus to .oga. It's already an OGG container and most clients prefer .oga extension.
	if ext == ".opus" {
		ext = ".oga"
	}

	finalFileName, err := yt.moveToOutput(diskFileNameTmp2, sanitizedTitle, ext)
	if err != nil {
		return err
	}

	info.DownloadURL = filepath.Join(yt.outPath, filepath.Base(finalFileName))
	if err := sendMsg(ctx, outCh, util.Msg{Key: KeyLinkStream, Value: info}); err != nil {
		return err
	}

	return sendMsg(ctx, outCh, util.Msg{
		Key: KeyCompleted,
		Value: Misc{
			Id:  id,
			Msg: "",
		},
	})
}

// moveToOutput moves a completed download into the output directory without
// overwriting an existing file. Concurrent finalizations are serialized so
// two jobs cannot choose the same destination.
func (yt *Download) moveToOutput(src, baseName, ext string) (string, error) {
	yt.finalizeMu.Lock()
	defer yt.finalizeMu.Unlock()

	outDir := filepath.Join(yt.webRoot, yt.outPath)
	for i := 1; i <= 1000; i++ {
		name := baseName
		if i > 1 {
			name = fmt.Sprintf("%s-%d", baseName, i)
		}
		dst := filepath.Join(outDir, name+ext)
		_, err := os.Stat(dst)
		if err == nil {
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		slog.Info("rename file", "src", src, "dst", dst)
		if err := os.Rename(src, dst); err != nil {
			return "", err
		}
		return dst, nil
	}
	return "", fmt.Errorf("unable to find available filename for %q", baseName+ext)
}

func getYTProgress(v string) *Progress {
	matches := ytProgressRe.FindStringSubmatch(v)
	if len(matches) != 5 {
		return nil
	}

	downloaded, err := strconv.ParseInt(matches[1], 10, 64)
	if err != nil {
		return nil
	}

	var total int64
	if matches[2] != "NA" {
		total, err = strconv.ParseInt(matches[2], 10, 64)
		if err != nil {
			return nil
		}
	} else {
		// for some reason we get decimal for the estimated bytes
		totalf, err := strconv.ParseFloat(matches[3], 64)
		if err != nil {
			return nil
		}
		total = int64(totalf)
	}
	if total <= 0 {
		return nil
	}

	p := &Progress{FileSize: total}
	p.Pct = float32(downloaded) / float32(total) * 100.0
	if p.Pct > 100 {
		p.Pct = 100
	}
	if p.Pct < 0 {
		p.Pct = 0
	}
	if eta, err := strconv.ParseInt(matches[4], 10, 64); err == nil {
		p.ETA = (time.Duration(eta) * time.Second).String()
	}
	return p
}
