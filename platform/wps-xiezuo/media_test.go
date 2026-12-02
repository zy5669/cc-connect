package wpsxiezuo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestIncomingAudioAndVideoReachHandler(t *testing.T) {
	data := []byte("test media")
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v7/chats/chat/messages/voice/resources/voice-key/download":
			if got := r.URL.Query().Get("file_name"); got != "audio.amr" {
				t.Errorf("voice file name = %q", got)
			}
			fmt.Fprintf(w, `{"code":0,"data":{"url":%q}}`, server.URL+"/voice")
		case "/v7/chats/chat/messages/clip/resources/video-key/download":
			fmt.Fprintf(w, `{"code":0,"data":{"url":%q}}`, server.URL+"/clip")
		case "/voice":
			w.Header().Set("Content-Type", "audio/amr")
			_, _ = w.Write(data)
		case "/clip":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(data)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	messages := make(chan *core.Message, 1)
	p := &Platform{
		baseURL: server.URL, httpClient: server.Client(),
		token: "token", tokenExpire: time.Now().Add(time.Hour),
		handler: func(_ core.Platform, msg *core.Message) { messages <- msg },
	}
	for _, input := range []string{
		`{"id":"voice","type":"audio","content":{"audio":{"media":{"codec":"amr","duration":3},"storage_key":"voice-key"}}}`,
		`{"id":"clip","type":"video","content":{"video":{"media":{"format":"mp4"},"storage_key":"video-key"}}}`,
	} {
		payload := `{"chat":{"id":"chat","type":"p2p"},"sender":{"id":"user","type":"user"},"message":` + input + "}"
		p.handleChatMessage([]byte(payload))
		select {
		case msg := <-messages:
			if msg.MessageID == "voice" {
				if audio := msg.Audio; audio == nil || audio.Format != "amr" || audio.Duration != 3 || !bytes.Equal(audio.Data, data) {
					t.Fatalf("invalid audio attachment: %+v", audio)
				}
			} else if len(msg.Files) != 1 || msg.Files[0].FileName != "video.mp4" ||
				msg.Files[0].MimeType != "video/mp4" || !bytes.Equal(msg.Files[0].Data, data) {
				t.Fatalf("invalid video attachment: %+v", msg.Files)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no message for %s", input)
		}
	}
}

func TestSendNativeMediaAndFileFallback(t *testing.T) {
	for _, tc := range []struct {
		kind, format, name, wantType string
	}{
		{kind: "audio", format: "wav", name: "audio.wav", wantType: "audio"},
		{kind: "video", format: "mp4", name: "clip.mp4", wantType: "video"},
		{kind: "audio", format: "mp3", name: "audio.mp3", wantType: "file"},
		{kind: "video", format: "webm", name: "clip.webm", wantType: "file"},
	} {
		t.Run(tc.kind+"/"+tc.format, func(t *testing.T) {
			data := []byte("test " + tc.format)
			sent := make(chan sendMessageRequest, 1)
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v7/chats/resources/upload":
					var upload resourceUploadRequest
					if err := json.NewDecoder(r.Body).Decode(&upload); err != nil ||
						upload.FileName != tc.name || upload.FileSize != int64(len(data)) {
						t.Errorf("unexpected upload request: %+v, %v", upload, err)
					}
					fmt.Fprintf(w, `{"code":0,"data":{"storage_key":"uploaded-key","upload_entry":{"method":"PUT","url":%q}}}`, server.URL+"/upload")
				case "/upload":
					body, err := io.ReadAll(r.Body)
					if r.Method != http.MethodPut || err != nil || !bytes.Equal(body, data) {
						t.Errorf("upload method=%s body=%q err=%v", r.Method, body, err)
					}
					w.WriteHeader(http.StatusNoContent)
				case "/v7/messages/create":
					var msg sendMessageRequest
					if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
						t.Error(err)
					}
					sent <- msg
					fmt.Fprint(w, `{"code":0}`)
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			p := &Platform{baseURL: server.URL, httpClient: server.Client(), token: "token", tokenExpire: time.Now().Add(time.Hour)}
			rc := replyContext{ChatID: "chat"}
			var err error
			if tc.kind == "audio" {
				err = p.SendAudio(context.Background(), rc, data, tc.format)
			} else {
				err = p.SendVideo(context.Background(), rc, data, tc.format, tc.name)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case msg := <-sent:
				if msg.Type != tc.wantType || msg.Receiver.ReceiverID != "chat" {
					t.Fatalf("unexpected message envelope: %+v", msg)
				}
				if tc.wantType == "file" {
					if msg.Content.File == nil || msg.Content.File.Local == nil ||
						msg.Content.File.Local.StorageKey != "uploaded-key" || msg.Content.File.Local.Name != tc.name {
						t.Fatalf("invalid fallback: %+v", msg.Content)
					}
					return
				}
				media := msg.Content.Video
				if tc.kind == "audio" {
					media = msg.Content.Audio
				}
				if media == nil || media.StorageKey != "uploaded-key" ||
					media.Media.Format != tc.format || media.Media.Size != int64(len(data)) {
					t.Fatalf("invalid native media: %+v", media)
				}
			default:
				t.Fatal("media message was not sent")
			}
		})
	}
}
