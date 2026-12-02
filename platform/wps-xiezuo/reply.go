package wpsxiezuo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type wpsMention struct {
	ID       string        `json:"id"`
	Identity wpsSenderInfo `json:"identity"`
}

type wpsQuotedMessage struct {
	Sender     wpsSenderInfo   `json:"sender"`
	Content    json.RawMessage `json:"content"`
	QuoteMsgID string          `json:"quote_msg_id"`
}

var wpsMentionTag = regexp.MustCompile(`(?is)<at\s+id\s*=\s*["']?([0-9]+)["']?\s*>.*?</at>`)

var errMessageUnavailable = errors.New("wps-xiezuo: message resource unavailable")

type quoteReplyMode uint8

const (
	quoteReplyNormal quoteReplyMode = iota
	quoteReplyOff
	quoteReplyAll
)

func parseQuoteReplyMode(raw any) (quoteReplyMode, error) {
	if raw == nil {
		return quoteReplyNormal, nil
	}
	if mode, ok := raw.(string); ok {
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "normal":
			return quoteReplyNormal, nil
		case "off":
			return quoteReplyOff, nil
		case "all":
			return quoteReplyAll, nil
		}
	}
	return quoteReplyNormal, fmt.Errorf("wps-xiezuo: quote_reply must be normal, off, or all")
}

// ProgressReplyContext chooses whether standalone progress quotes the request.
func (p *Platform) ProgressReplyContext(rctx any) any {
	if rc, ok := rctx.(replyContext); ok && p.quoteReply != quoteReplyAll {
		rc.MessageID = ""
		return rc
	}
	return rctx
}

func (p *Platform) isBotIdentity(identity wpsSenderInfo) bool {
	if p.appID == "" || !(strings.EqualFold(identity.Type, "sp") || strings.EqualFold(identity.Type, "app")) {
		return false
	}
	return identity.ID == p.appID || identity.AppID == p.appID
}

func (p *Platform) mentionsBot(mentions []wpsMention) bool {
	for _, mention := range mentions {
		if p.isBotIdentity(mention.Identity) {
			return true
		}
	}
	return false
}

func (p *Platform) removeBotMentions(text string, mentions []wpsMention) string {
	if !p.mentionsBot(mentions) {
		return text
	}
	return strings.TrimSpace(wpsMentionTag.ReplaceAllStringFunc(text, func(tag string) string {
		id := wpsMentionTag.FindStringSubmatch(tag)[1]
		for _, mention := range mentions {
			if mention.ID == id && p.isBotIdentity(mention.Identity) {
				return ""
			}
		}
		return tag
	}))
}

func wpsMessagePath(chatID, messageID string) (string, error) {
	if chatID == "" || chatID == "." || chatID == ".." || messageID == "" || messageID == "." || messageID == ".." {
		return "", fmt.Errorf("wps-xiezuo: invalid chat or message ID")
	}
	return "/v7/chats/" + url.PathEscape(chatID) + "/messages/" + url.PathEscape(messageID), nil
}

func (p *Platform) lookupQuotedMessage(msg wpsMessageData) *wpsQuotedMessage {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	quoted, err := p.getQuotedMessage(ctx, msg.Chat.ID, msg.Message.QuoteMsgID)
	if err != nil {
		slog.Debug("wps-xiezuo: quoted message unavailable", "error", core.SafeError(err, p.appSecret))
		return nil
	}
	return quoted
}

func (p *Platform) getQuotedMessage(ctx context.Context, chatID, messageID string) (*wpsQuotedMessage, error) {
	path, err := wpsMessagePath(chatID, messageID)
	if err != nil {
		return nil, err
	}
	token, err := p.getToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("get quote token: %w", err)
	}
	body, err := p.doSignedJSON(ctx, http.MethodGet, path, token, "application/json", maxResourceAPIResponse)
	if err != nil {
		return nil, fmt.Errorf("get quote: %w", err)
	}
	var result struct {
		Code int               `json:"code"`
		Data *wpsQuotedMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse quote: %w", err)
	}
	if result.Code != 0 || result.Data == nil {
		return nil, fmt.Errorf("get quote API: code %d, missing data %t", result.Code, result.Data == nil)
	}
	return result.Data, nil
}

func (p *Platform) quotedContext(msg wpsMessageData) string {
	if msg.Message.QuoteMsgID == "" {
		return ""
	}
	quoted := msg.quoted
	if quoted == nil {
		quoted = p.lookupQuotedMessage(msg)
	}
	if quoted == nil {
		return ""
	}
	text := extractText(quoted.Content)
	if text == "" {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		lines = append(lines, "> "+line)
	}
	return strings.Join(lines, "\n") + "\n"
}
