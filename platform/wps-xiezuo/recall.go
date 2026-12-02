package wpsxiezuo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

var errNoQuotedMessage = errors.New("WPS did not return a quoted message ID for this request")

func (p *Platform) SetLocalizer(localizer core.Localizer) {
	p.localizer.Store(&localizer)
}

func isRecallRequest(text string) bool {
	text = strings.TrimRight(strings.TrimSpace(text), "。.!！")
	switch strings.ToLower(text) {
	case "/recall", "撤回", "撤回这条消息", "请撤回这条消息", "帮我撤回这条消息",
		"收回這則訊息", "請收回這則訊息", "幫我收回這則訊息",
		"recall this message", "please recall this message",
		"このメッセージを取り消して", "retira este mensaje":
		return true
	default:
		return false
	}
}

func (p *Platform) handleRecallRequest(message wpsMessageData) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	key := core.MsgBotRecallSuccess
	switch err := p.recallQuotedMessage(ctx, message); {
	case errors.Is(err, errNoQuotedMessage):
		key = core.MsgBotRecallUsage
	case err != nil:
		slog.Warn("wps-xiezuo: recall message failed", "request_message_id", message.Message.ID, "error", err)
		key = core.MsgBotRecallFailed
	case !p.recallNotify:
		return
	}
	localize := core.NewI18n(core.LangEnglish).T
	if configured := p.localizer.Load(); configured != nil && *configured != nil {
		localize = *configured
	}
	if err := p.Reply(ctx, replyContext{ChatID: message.Chat.ID}, localize(key)); err != nil {
		slog.Warn("wps-xiezuo: send recall result failed", "error", err)
	}
}

func (p *Platform) recallQuotedMessage(ctx context.Context, msg wpsMessageData) error {
	target := strings.TrimSpace(msg.Message.QuoteMsgID)
	if target == "" && msg.Message.ID != "" {
		// The message detail API can include the quote even when the event omits it.
		detail, err := p.getQuotedMessage(ctx, msg.Chat.ID, msg.Message.ID)
		if err != nil {
			return fmt.Errorf("resolve quote for recall: %w", err)
		}
		target = strings.TrimSpace(detail.QuoteMsgID)
	}
	if target == "" || target == msg.Message.ID {
		return errNoQuotedMessage
	}
	if err := p.RecallMessage(ctx, msg.Chat.ID, target); err != nil {
		return err
	}
	slog.Info("wps-xiezuo: quoted message recalled", "message_id", target, "request_message_id", msg.Message.ID)
	return nil
}

// RecallMessage asks WPS to withdraw a message sent by this application.
func (p *Platform) RecallMessage(ctx context.Context, chatID, messageID string) error {
	path, err := wpsMessagePath(chatID, messageID)
	if err != nil {
		return fmt.Errorf("recall: %w", err)
	}
	token, err := p.getToken(ctx)
	if err != nil {
		return fmt.Errorf("wps-xiezuo: recall: get token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+path+"/recall", nil)
	if err != nil {
		return fmt.Errorf("wps-xiezuo: recall: create request: %s", core.SafeError(err, p.appSecret, token))
	}
	const contentType = "application/json"
	req.Header = p.signKSO1Header(req.Method, req.URL.RequestURI(), contentType, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)

	resp, err := p.client().Do(req)
	if err != nil {
		return fmt.Errorf("wps-xiezuo: recall: request: %s", core.SafeError(err, p.appSecret, token))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResourceAPIResponse+1))
	if err != nil {
		return fmt.Errorf("wps-xiezuo: recall: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return core.HTTPError("wps-xiezuo: recall", resp.StatusCode, body, p.appSecret, token)
	}
	if len(body) > maxResourceAPIResponse {
		return fmt.Errorf("wps-xiezuo: recall: response exceeds %d bytes", maxResourceAPIResponse)
	}
	var result struct {
		Code *int   `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("wps-xiezuo: recall: parse response: %w", err)
	}
	if result.Code == nil {
		return fmt.Errorf("wps-xiezuo: recall: response missing code")
	}
	if *result.Code != 0 {
		return fmt.Errorf("wps-xiezuo: recall: API code %d (%s)", *result.Code, core.HTTPErrorMessage(result.Msg, p.appSecret, token))
	}
	return nil
}
