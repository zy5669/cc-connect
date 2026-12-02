package wpsxiezuo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestQuoteReplyModesWithAgentProgress(t *testing.T) {
	const quotePath = "/v7/chats/chat/messages/request/reply"
	const standalonePath = "/v7/messages/create"
	for _, tc := range []struct {
		name         string
		mode         string
		progressPath string
		regularPath  string
	}{
		{name: "default", progressPath: standalonePath, regularPath: quotePath},
		{name: "normal", mode: "normal", progressPath: standalonePath, regularPath: quotePath},
		{name: "off", mode: "off", progressPath: standalonePath, regularPath: standalonePath},
		{name: "all", mode: "all", progressPath: quotePath, regularPath: quotePath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type outgoing struct{ text, path string }
			sent := make(chan outgoing, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case quotePath, standalonePath:
					var req sendMessageRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Content.Text == nil {
						t.Errorf("invalid text message: %+v, %v", req, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					sent <- outgoing{req.Content.Text.Content, r.URL.Path}
				case "/v7/chats/chat/messages/request/reactions/create", "/v7/chats/chat/messages/request/reactions/delete":
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				fmt.Fprint(w, `{"code":0}`)
			}))
			defer server.Close()
			opts := map[string]any{"app_id": "test", "app_secret": "test", "base_url": server.URL, "allow_from": "user"}
			if tc.mode != "" {
				opts["quote_reply"] = tc.mode
			}
			platform, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			p := platform.(*Platform)
			p.token, p.tokenExpire = "test", time.Now().Add(time.Hour)
			session := &progressTestSession{events: make(chan core.Event, 4)}
			engine := core.NewEngine("test", &progressTestAgent{session: session}, []core.Platform{p}, "", core.LangEnglish)
			engine.SetDisplayConfig(core.DisplayCfg{Mode: "full", ThinkingMessages: true, ToolMessages: true})
			defer func() { _ = engine.Stop() }()
			p.handler = engine.ReceiveMessage
			p.handleChatMessage([]byte(`{"chat":{"id":"chat","type":"p2p"},"sender":{"id":"user","type":"user"},"message":{"id":"request","type":"text","content":{"text":{"content":"Work on this"}}}}`))
			seen := make(map[string]bool)
			for !seen["💭 Final answer"] {
				select {
				case msg := <-sent:
					wantPath := tc.progressPath
					if strings.HasPrefix(msg.text, "💭 Final answer") {
						wantPath = tc.regularPath
					}
					if msg.path != wantPath {
						preview := []rune(msg.text)
						t.Errorf("path for %q = %s, want %s", string(preview[:min(50, len(preview))]), msg.path, wantPath)
					}
					for _, marker := range []string{"thinking details", "Tool #1: shell", "continued tool input", "tool output", "💭 Final answer"} {
						if strings.Contains(msg.text, marker) {
							seen[marker] = true
						}
					}
					if strings.Contains(msg.text, "continued tool input") && strings.Contains(msg.text, "Tool #1: shell") {
						t.Fatal("tool input was not split")
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("missing final answer, saw %v", seen)
				}
			}
			for _, marker := range []string{"thinking details", "Tool #1: shell", "continued tool input", "tool output"} {
				if !seen[marker] {
					t.Errorf("missing message containing %q", marker)
				}
			}
		})
	}
}

type progressTestAgent struct{ session *progressTestSession }

func (*progressTestAgent) Name() string { return "test" }
func (*progressTestAgent) Stop() error  { return nil }
func (*progressTestAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (a *progressTestAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return a.session, nil
}

type progressTestSession struct{ events chan core.Event }

func (s *progressTestSession) Send(string, string, []core.ImageAttachment, []core.FileAttachment) error {
	s.events <- core.Event{Type: core.EventThinking, Content: "thinking details"}
	s.events <- core.Event{Type: core.EventToolUse, ToolName: "shell", ToolInput: "echo " + strings.Repeat("x", 4200) + "\ncontinued tool input"}
	s.events <- core.Event{Type: core.EventToolResult, ToolName: "shell", ToolResult: "tool output"}
	s.events <- core.Event{Type: core.EventResult, Content: "💭 Final answer", Done: true}
	return nil
}
func (s *progressTestSession) Events() <-chan core.Event                           { return s.events }
func (*progressTestSession) CurrentSessionID() string                              { return "agent-session" }
func (*progressTestSession) Alive() bool                                           { return true }
func (*progressTestSession) Close() error                                          { return nil }
func (*progressTestSession) RespondPermission(string, core.PermissionResult) error { return nil }

func TestGroupMentionAndQuotedReply(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/v7/chats/chat/messages/bot-message":
			if r.Method != http.MethodGet || r.Header.Get("Content-Type") != "application/json" ||
				r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-Kso-Authorization") == "" {
				t.Errorf("invalid quote lookup request: %s", r.Method)
			}
			fmt.Fprint(w, `{"code":0,"data":{"sender":{"type":"sp","id":"bot"},"content":{"text":{"content":"First line\nSecond line"}}}}`)
		case "/v7/chats/chat/messages/user-message":
			fmt.Fprint(w, `{"code":0,"data":{"sender":{"type":"user","id":"someone"},"content":{"text":{"content":"Other user's message"}}}}`)
		case "/v7/chats/chat/messages/follow-up/reply":
			var body map[string]json.RawMessage
			if r.Method != http.MethodPost {
				t.Errorf("reply method = %s", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["receiver"] != nil ||
				string(body["type"]) != `"text"` || !strings.Contains(string(body["content"]), "answer") {
				t.Errorf("invalid reply body: %v, %v", body, err)
			}
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var received []core.Message
	platform, err := New(map[string]any{"app_id": "bot", "app_secret": "secret", "base_url": server.URL, "allow_from": "allowed-user"})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*Platform)
	p.token = "token"
	p.tokenExpire = time.Now().Add(time.Hour)
	p.handler = func(_ core.Platform, msg *core.Message) { received = append(received, *msg) }
	input := wpsMessageData{
		Chat:   wpsChatInfo{ID: "chat", Type: "group"},
		Sender: wpsSenderInfo{ID: "allowed-user", Type: "user"},
		Message: wpsMessageInfo{
			ID: "follow-up", Type: "text",
			Content: json.RawMessage(`{"text":{"content":"Clarify this"}}`),
		},
	}
	p.processChatMessage(input)
	input.Message.QuoteMsgID = "user-message"
	p.processChatMessage(input)
	if len(received) != 0 {
		t.Fatalf("group filter forwarded unrelated messages: %v", received)
	}
	input.Message.QuoteMsgID = "bot-message"
	p.processChatMessage(input)
	if len(received) != 1 || received[0].Content != "Clarify this" ||
		received[0].ExtraContent != "> First line\n> Second line\n" {
		t.Fatalf("quoted reply did not include its original text: %+v", received)
	}
	if err := p.Send(t.Context(), received[0].ReplyCtx, "answer"); err != nil {
		t.Fatal(err)
	}
	input.Message.QuoteMsgID = ""
	input.Message.Mentions = []wpsMention{{ID: "0", Identity: wpsSenderInfo{Type: "sp", ID: "bot"}}}
	input.Message.Content = json.RawMessage(`{"text":{"content":"<at id=\"0\">Bot</at> check this"}}`)
	p.processChatMessage(input)
	if len(received) != 2 || received[1].Content != "check this" {
		t.Fatalf("group mention was not recognized and removed: %+v", received)
	}
	input.Chat.Type = "p2p"
	input.Message.Mentions = nil
	input.Message.Content = json.RawMessage(`{"text":{"content":"private message"}}`)
	p.processChatMessage(input)
	if len(received) != 3 || received[2].Content != "private message" {
		t.Fatalf("private message did not reach the handler: %+v", received)
	}
	server.Close()
	want := "GET /v7/chats/chat/messages/user-message GET /v7/chats/chat/messages/bot-message POST /v7/chats/chat/messages/follow-up/reply"
	if got := strings.Join(requests, " "); got != want {
		t.Errorf("requests = %q, want %q", got, want)
	}
}

func TestGroupReplyAllExplicitlyAllowsUnmentionedMessages(t *testing.T) {
	platform, err := New(map[string]any{"app_id": "bot", "app_secret": "secret", "allow_from": "user", "group_reply_all": true})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*Platform)
	received := ""
	p.handler = func(_ core.Platform, msg *core.Message) { received = msg.Content }
	p.processChatMessage(wpsMessageData{
		Chat:   wpsChatInfo{ID: "chat", Type: "group"},
		Sender: wpsSenderInfo{ID: "user", Type: "user"},
		Message: wpsMessageInfo{
			ID: "message", Type: "text",
			Content: json.RawMessage(`{"text":{"content":"hello group"}}`),
		},
	})
	if received != "hello group" {
		t.Fatalf("received %q, want the unmentioned group message", received)
	}
}

func TestReplyFallsBackOnlyWhenTargetUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         int
		body           string
		wantNewMessage bool
	}{
		{name: "missing quote", status: 400, body: `{"code":400000103}`, wantNewMessage: true},
		{name: "missing endpoint", status: 404, wantNewMessage: true},
		{name: "uncertain delivery", status: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v7/chats/chat/messages/original/reply":
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
				case "/v7/messages/create":
					created <- struct{}{}
					fmt.Fprint(w, `{"code":0}`)
				default:
					t.Errorf("unexpected send: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			p := &Platform{baseURL: server.URL, httpClient: server.Client(), token: "token", tokenExpire: time.Now().Add(time.Hour)}
			err := p.Reply(t.Context(), replyContext{ChatID: "chat", MessageID: "original"}, "reply")
			if (err == nil) != tc.wantNewMessage || (len(created) == 1) != tc.wantNewMessage {
				t.Errorf("standalone sends = %d, error = %v", len(created), err)
			}
		})
	}
}
