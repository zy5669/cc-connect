package wpsxiezuo

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestRecallQuotedBotMessage(t *testing.T) {
	const appID = "test-app"
	const appSecret = "test-secret"
	const token = "test-access-token"
	const successPath = "/v7/chats/chat%2F001/messages/bot%2F001/recall"
	const rejectedPath = "/v7/chats/chat%2F001/messages/user-message/recall"

	recalls := make(chan string, 4)
	replies := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.RequestURI {
		case "/oauth2/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") != "client_credentials" ||
				r.Form.Get("client_id") != appID || r.Form.Get("client_secret") != appSecret {
				t.Error("wrong token grant credentials")
			}
			fmt.Fprintf(w, `{"access_token":%q,"expires_in":7200}`, token)
		case successPath, rejectedPath:
			checkRecallRequest(t, r, appID, appSecret, token)
			recalls <- r.RequestURI
			if r.RequestURI == rejectedPath {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"code":403000001,"msg":"only the sender may recall this message"}`)
				return
			}
			fmt.Fprint(w, `{"code":0,"msg":"success","data":{}}`)
		case "/v7/chats/chat%2F001/messages/without-quote":
			fmt.Fprint(w, `{"code":0,"data":{"id":"without-quote"}}`)
		case "/v7/chats/chat%2F001/messages/quote-from-detail", "/v7/chats/chat%2F001/messages/group-quote-from-detail":
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("message detail request did not use application authentication")
			}
			fmt.Fprint(w, `{"code":0,"data":{"quote_msg_id":"bot/001"}}`)
		case "/v7/messages/create":
			var request sendMessageRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			if request.Receiver.ReceiverID != "chat/001" || request.Content.Text == nil {
				t.Errorf("invalid confirmation message: %+v", request)
				return
			}
			replies <- request.Content.Text.Content
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Errorf("unexpected request: %s", r.RequestURI)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	p := &Platform{
		appID: appID, appSecret: appSecret, baseURL: server.URL, httpClient: server.Client(),
		allowFrom: "allowed-user", requireGroupMention: true, recallNotify: true,
	}
	p.handler = func(_ core.Platform, _ *core.Message) { t.Error("recall request reached the agent") }
	i18n := core.NewI18n(core.LangChinese)
	p.SetLocalizer(i18n.T)

	for _, tc := range []struct {
		id        string
		quoteID   string
		chatType  string
		text      string
		wantPath  string
		wantReply core.MsgKey
	}{
		{id: "without-quote", text: "/recall", wantReply: core.MsgBotRecallUsage},
		{id: "quote-other-sender", text: "/recall", quoteID: "user-message", wantPath: rejectedPath, wantReply: core.MsgBotRecallFailed},
		{id: "quote-bot", text: "帮我撤回这条消息。", quoteID: "bot/001", wantPath: successPath, wantReply: core.MsgBotRecallSuccess},
		{id: "quote-from-detail", text: "/recall", wantPath: successPath, wantReply: core.MsgBotRecallSuccess},
		{id: "group-quote-from-detail", chatType: "group", text: "/recall", wantPath: successPath, wantReply: core.MsgBotRecallSuccess},
	} {
		chatType := tc.chatType
		if chatType == "" {
			chatType = "p2p"
		}
		payload := map[string]any{
			"company_id": "company",
			"chat":       map[string]string{"id": "chat/001", "type": chatType},
			"sender":     map[string]string{"id": "allowed-user", "type": "user"},
			"message": map[string]any{
				"id": tc.id, "type": "text", "quote_msg_id": tc.quoteID,
				"content": map[string]any{"text": map[string]string{"content": tc.text}},
			},
		}
		p.handleEvent(encryptEventForTest(appID, appSecret, "kso.app_chat.message", "create", payload))
		select {
		case reply := <-replies:
			if want := i18n.T(tc.wantReply); reply != want {
				t.Errorf("%s: got %q, want %q", tc.id, reply, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: no reply from the bot", tc.id)
		}
		select {
		case path := <-recalls:
			if path != tc.wantPath {
				t.Errorf("%s: recall path = %q, want %q", tc.id, path, tc.wantPath)
			}
		default:
			if tc.wantPath != "" {
				t.Errorf("%s: recall request was not sent", tc.id)
			}
		}
	}
}

func TestRecallSuccessNotificationIsOffByDefault(t *testing.T) {
	var recallCount, noticeCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v7/chats/chat/messages/bot-message/recall":
			recallCount++
		case "/v7/messages/create":
			noticeCount++
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer server.Close()

	platform, err := New(map[string]any{"app_id": "test", "app_secret": "test", "base_url": server.URL})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*Platform)
	p.token, p.tokenExpire = "test", time.Now().Add(time.Hour)
	p.handleRecallRequest(wpsMessageData{
		Chat: wpsChatInfo{ID: "chat"}, Message: wpsMessageInfo{ID: "request", QuoteMsgID: "bot-message"},
	})
	server.Close()
	if recallCount != 1 || noticeCount != 0 {
		t.Fatalf("recall calls=%d notice calls=%d, want one recall and no notice", recallCount, noticeCount)
	}
}

func checkRecallRequest(t *testing.T, r *http.Request, appID, appSecret, token string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+token {
		t.Errorf("Authorization = %q, want application Bearer token", got)
	}
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("unexpected method or Content-Type: %s %q", r.Method, r.Header.Get("Content-Type"))
	}
	if body, err := io.ReadAll(r.Body); err != nil || len(body) != 0 {
		t.Errorf("recall body = %q, error = %v, want an empty body", body, err)
	}
	date := r.Header.Get("X-Kso-Date")
	if _, err := http.ParseTime(date); err != nil {
		t.Errorf("invalid KSO-1 date %q: %v", date, err)
	}
	mac := hmac.New(sha256.New, []byte(appSecret))
	fmt.Fprint(mac, "KSO-1POST"+r.RequestURI+"application/json"+date)
	want := "KSO-1 " + appID + ":" + hex.EncodeToString(mac.Sum(nil))
	if got := r.Header.Get("X-Kso-Authorization"); got != want {
		t.Errorf("signature = %q, want %q", got, want)
	}
}

func TestRecallMessage_RejectsUnsuccessfulResponse(t *testing.T) {
	const token = "test-access-token"
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "HTTP failure", status: http.StatusForbidden, body: `{"message":"` + token + `"}`, want: "HTTP 403"},
		{name: "API failure", status: http.StatusOK, body: `{"code":403000001,"msg":"` + token + `"}`, want: "API code 403000001"},
		{name: "missing code", status: http.StatusOK, body: `{"data":{}}`, want: "missing code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			p := &Platform{baseURL: server.URL, httpClient: server.Client(), token: token, tokenExpire: time.Now().Add(time.Hour)}
			err := p.RecallMessage(t.Context(), "chat", "message")
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), token) {
				t.Fatalf("RecallMessage error = %v, want %q with no credential", err, tc.want)
			}
		})
	}
}
