package dingtalk

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"yobo/server/internal/workspace"
)

// MediaTools resolves optional converters from the managed runtime path.
type MediaTools struct{ Path string }

func AttachmentName(name, kind string, data []byte) string {
	if filepath.Ext(name) == "" || kind == "picture" {
		mime := http.DetectContentType(data)
		if kind == "picture" && strings.HasPrefix(mime, "image/") {
			name = strings.TrimSuffix(name, filepath.Ext(name))
		}
		switch mime {
		case "image/jpeg":
			name += ".jpg"
		case "image/png":
			name += ".png"
		case "image/gif":
			name += ".gif"
		case "image/webp":
			name += ".webp"
		case "image/bmp":
			name += ".bmp"
		case "video/mp4":
			name += ".mp4"
		case "audio/mpeg":
			name += ".mp3"
		case "audio/wave":
			name += ".wav"
		case "application/ogg", "audio/ogg":
			name += ".ogg"
		case "application/pdf":
			name += ".pdf"
		case "text/html; charset=utf-8":
			name += ".html"
		default:
			if kind == "audio" || kind == "voice" {
				name += ".amr"
			} else if kind == "video" {
				name += ".mp4"
			}
		}
	}
	return name
}

func (m MediaTools) Voice(ctx context.Context, data []byte) ([]byte, string) {
	audio := m.Run(ctx, "ffmpeg", data, 2<<20, "-v", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-vn", "-ar", "16000", "-ac", "1", "-c:a", "libopus", "-b:a", "24k", "-f", "ogg", "pipe:1")
	if len(audio) == 0 {
		return nil, ""
	}
	// An Ogg stream on stdin may not expose format duration. Sum the packets.
	times := m.Run(ctx, "ffprobe", audio, 1<<20, "-v", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-of", "csv=p=0", "-select_streams", "a:0", "-show_entries", "packet=duration_time")
	return audio, mediaDuration(times, 1000)
}

func (m MediaTools) Video(ctx context.Context, data []byte) ([]byte, string) {
	// MP4s with the index at the end need a seekable input. Disable external references.
	f, err := os.CreateTemp("", "yobo-dingtalk-video-*.mp4")
	if err != nil {
		return nil, ""
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return nil, ""
	}
	input := []string{"-v", "error", "-protocol_whitelist", "file,pipe", "-f", "mov", "-enable_drefs", "0", "-i", f.Name()}
	cover := m.Run(ctx, "ffmpeg", nil, 1<<20, append(input, "-frames:v", "1", "-vf", "scale=480:-2", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")...)
	out := m.Run(ctx, "ffprobe", nil, 256, append(input, "-of", "csv=p=0", "-show_entries", "format=duration")...)
	return cover, mediaDuration(out, 1)
}

func mediaDuration(out []byte, units int) string {
	var seconds float64
	for _, field := range strings.Fields(string(out)) {
		if n, err := strconv.ParseFloat(strings.TrimRight(field, ","), 64); err == nil && n > 0 && n <= 86400 {
			seconds += n
		}
	}
	if seconds == 0 || seconds > 86400 {
		return ""
	}
	return strconv.FormatInt(max(1, int64(seconds*float64(units)+0.5)), 10)
}

func (m MediaTools) Run(ctx context.Context, name string, input []byte, limit int, args ...string) []byte {
	for _, dir := range filepath.SplitList(m.Path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		path, err := exec.LookPath(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Stdin = bytes.NewReader(input)
		var output limitedMediaOutput
		output.remaining = limit
		cmd.Stdout = &output
		if cmd.Run() == nil {
			return output.Bytes()
		}
		return nil
	}
	return nil
}

type limitedMediaOutput struct {
	bytes.Buffer
	remaining int
}

func (o *limitedMediaOutput) Write(p []byte) (int, error) {
	if len(p) > o.remaining {
		return 0, errors.New("Media conversion exceeded its output limit.")
	}
	o.remaining -= len(p)
	return o.Buffer.Write(p)
}

func (m MediaTools) AttachmentText(ctx context.Context, name string, data []byte) string {
	if len(data) == 0 || len(data) > 2<<20 {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(name))
	var text string
	switch ext {
	case ".docx":
		text, _ = workspace.DocxText(data)
	case ".pdf":
		text = string(m.Run(ctx, "pdftotext", data, 1<<16, "-f", "1", "-l", "12", "-", "-"))
	case ".html", ".htm":
		var body strings.Builder
		skip := ""
		tokenizer := html.NewTokenizer(bytes.NewReader(data))
		for {
			kind := tokenizer.Next()
			if kind == html.ErrorToken {
				if tokenizer.Err() == io.EOF {
					text = body.String()
				}
				break
			}
			switch kind {
			case html.StartTagToken:
				tag, _ := tokenizer.TagName()
				if string(tag) == "script" || string(tag) == "style" {
					skip = string(tag)
				}
			case html.EndTagToken:
				tag, _ := tokenizer.TagName()
				if string(tag) == skip {
					skip = ""
				}
			case html.TextToken:
				if skip == "" {
					body.Write(tokenizer.Text())
					body.WriteByte(' ')
				}
			}
		}
	default:
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return ""
		}
		contentType := mime.TypeByExtension(ext)
		switch ext {
		case ".txt", ".md", ".markdown", ".csv", ".json", ".xml", ".log":
			text = string(data)
		default:
			if strings.HasPrefix(contentType, "text/") || strings.HasPrefix(http.DetectContentType(data), "text/plain") {
				text = string(data)
			}
		}
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if clipped := truncateRunes(text, 6000); clipped != text {
		return clipped + "\n[Attachment excerpt truncated]"
	}
	return text
}
