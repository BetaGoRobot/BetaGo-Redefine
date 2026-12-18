package larkmsg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/larkforward"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// ExpandForwardedEvent resolves only merged-forward events. Ordinary events keep
// their event-delivered content and do not query the message API.
func ExpandForwardedEvent(ctx context.Context, event *larkim.P2MessageReceiveV1) (*larkim.P2MessageReceiveV1, error) {
	return expandForwardedEvent(ctx, event, GetMsgFullByID)
}

func expandForwardedEvent(
	ctx context.Context,
	event *larkim.P2MessageReceiveV1,
	lookup func(context.Context, string) *larkim.GetMessageResp,
) (*larkim.P2MessageReceiveV1, error) {
	if event == nil || event.Event == nil || event.Event.Message == nil ||
		event.Event.Message.MessageType == nil || *event.Event.Message.MessageType != larkforward.Type {
		return event, nil
	}
	message := event.Event.Message
	if message.MessageId == nil || strings.TrimSpace(*message.MessageId) == "" ||
		message.ChatId == nil || strings.TrimSpace(*message.ChatId) == "" {
		return nil, errors.New("merged-forward event has no message or chat ID")
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp := lookup(lookupCtx, *message.MessageId)
	if resp == nil {
		return nil, errors.New("merged-forward lookup returned no response")
	}
	if !resp.Success() {
		return nil, fmt.Errorf("merged-forward lookup failed with code %d", resp.Code)
	}
	if resp.Data == nil {
		return nil, errors.New("merged-forward lookup returned no data")
	}
	bundle, err := larkforward.Parse(*message.MessageId, resp.Data.Items)
	if err != nil {
		return nil, fmt.Errorf("parse merged-forward lookup: %w", err)
	}
	if bundle.Root.ChatId == nil || *bundle.Root.ChatId != *message.ChatId {
		return nil, errors.New("merged-forward root chat does not match inbound event")
	}
	text, err := bundle.Text()
	if err != nil {
		return nil, fmt.Errorf("render merged-forward lookup: %w", err)
	}
	content, err := json.Marshal(larkforward.Content{
		Content:  "Merged and Forwarded Message",
		Text:     text,
		Messages: bundle.Items,
	})
	if err != nil {
		return nil, fmt.Errorf("encode merged-forward content: %w", err)
	}
	// Clone only the containers that change. Sender/header/mentions and all other
	// outer metadata remain authoritative; children never become ingress events.
	resolved := *event
	data := *event.Event
	resolvedMessage := *message
	resolvedContent := string(content)
	resolvedMessage.Content = &resolvedContent
	data.Message = &resolvedMessage
	resolved.Event = &data
	return &resolved, nil
}
