package wpsxiezuo

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

var (
	_ core.AudioSender = (*Platform)(nil)
	_ core.VideoSender = (*Platform)(nil)
)

type wpsMediaContent struct {
	Media      wpsMediaInfo `json:"media"`
	StorageKey string       `json:"storage_key"`
}

type wpsMediaInfo struct {
	Format   string `json:"format,omitempty"`
	Codec    string `json:"codec,omitempty"`
	Duration int    `json:"duration,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

func (p *Platform) handleAVMessage(msg wpsMessageData) {
	var content wpsMessageContent
	if err := json.Unmarshal(msg.Message.Content, &content); err != nil {
		slog.Warn("wps-xiezuo: parse audio/video content failed", "error", err, "msg_id", msg.Message.ID)
		return
	}
	kind := strings.ToLower(msg.Message.Type)
	media := content.Video
	if kind == "audio" {
		media = content.Audio
	}
	if media == nil || strings.TrimSpace(media.StorageKey) == "" {
		slog.Warn("wps-xiezuo: audio/video message missing storage_key", "msg_id", msg.Message.ID, "type", kind)
		return
	}
	if err := p.validateAttachmentSize(media.Media.Size); err != nil {
		slog.Warn("wps-xiezuo: audio/video rejected", "error", err, "msg_id", msg.Message.ID, "type", kind)
		return
	}
	format := normalizedMediaFormat(media.Media.Format)
	if format == "" && kind == "audio" && strings.EqualFold(media.Media.Codec, "amr") {
		format = "amr"
	}
	fileName := mediaFileName(kind, format)
	data, responseType, err := p.downloadMessageResource(msg.Chat.ID, msg.Message.ID, media.StorageKey, fileName)
	if err != nil {
		slog.Warn("wps-xiezuo: audio/video download failed", "error", err, "msg_id", msg.Message.ID, "type", kind)
		return
	}
	contentType := chooseAttachmentMIME("", responseType, fileName, data)
	if format != "" && !strings.HasPrefix(contentType, kind+"/") {
		contentType = kind + "/" + format
	}
	if kind == "audio" {
		if format == "" && strings.HasPrefix(contentType, "audio/") {
			format = normalizedMediaFormat(contentType)
		}
		p.dispatchChatMessage(msg, "", nil, nil, &core.AudioAttachment{
			MimeType: contentType, Data: data, Format: format, Duration: media.Media.Duration,
		})
		return
	}
	if format == "" && strings.HasPrefix(contentType, "video/") {
		fileName = mediaFileName(kind, normalizedMediaFormat(contentType))
	}
	p.dispatchChatMessage(msg, "", nil, []core.FileAttachment{{
		MimeType: contentType, Data: data, FileName: fileName,
	}}, nil)
}

// SendAudio sends WAV as a native WPS audio message and other formats as files.
func (p *Platform) SendAudio(ctx context.Context, rctx any, data []byte, format string) error {
	format = normalizedMediaFormat(format)
	fileName := mediaFileName("audio", format)
	if format != "wav" {
		return p.SendFile(ctx, rctx, core.FileAttachment{FileName: fileName, Data: data})
	}
	return p.sendNativeMedia(ctx, rctx, "audio", fileName, format, data)
}

// SendVideo sends MP4 as a native WPS video message and other formats as files.
func (p *Platform) SendVideo(ctx context.Context, rctx any, data []byte, format, fileName string) error {
	if format = normalizedMediaFormat(format); format == "" {
		format = normalizedMediaFormat(filepath.Ext(fileName))
	}
	fileName = sanitizeAttachmentName(fileName, mediaFileName("video", format))
	if format != "mp4" {
		return p.SendFile(ctx, rctx, core.FileAttachment{FileName: fileName, Data: data})
	}
	return p.sendNativeMedia(ctx, rctx, "video", fileName, format, data)
}

func (p *Platform) sendNativeMedia(ctx context.Context, rctx any, kind, fileName, format string, data []byte) error {
	rc, ok := rctx.(replyContext)
	if !ok {
		return fmt.Errorf("wps-xiezuo: send %s: invalid reply context type %T", kind, rctx)
	}
	if err := p.validateAttachmentSize(int64(len(data))); err != nil {
		return fmt.Errorf("wps-xiezuo: send %s: %w", kind, err)
	}
	key, err := p.uploadMessageResource(ctx, fileName, data)
	if err != nil {
		return fmt.Errorf("wps-xiezuo: send %s: %w", kind, err)
	}
	media := &wpsMediaContent{
		Media: wpsMediaInfo{Format: format, Size: int64(len(data))}, StorageKey: key,
	}
	req := sendMessageRequest{Type: kind, Receiver: receiverInfo{Type: "chat", ReceiverID: rc.ChatID}}
	if kind == "audio" {
		req.Content.Audio = media
	} else {
		req.Content.Video = media
	}
	return p.createWPSMessage(ctx, req)
}

func normalizedMediaFormat(format string) string {
	format = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(format)), ".")
	if value, _, err := mime.ParseMediaType(format); err == nil {
		if _, subtype, ok := strings.Cut(value, "/"); ok {
			format = strings.TrimPrefix(subtype, "x-")
		}
	}
	switch format {
	case "wave", "vnd.wave":
		return "wav"
	case "mpeg":
		return "mp3"
	case "quicktime":
		return "mov"
	case "amr", "aac", "flac", "m4a", "mkv", "mov", "mp3", "mp4", "ogg", "opus", "pcm", "silk", "wav", "webm":
		return format
	default:
		return ""
	}
}

func mediaFileName(kind, format string) string {
	if format == "" {
		return kind
	}
	return kind + "." + format
}
