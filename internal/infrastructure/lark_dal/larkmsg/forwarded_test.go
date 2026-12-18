package larkmsg

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestPreGetTextMsgResolvedForward(t *testing.T) {
	const content = `{"content":"Merged and Forwarded Message","forwarded_text":"[合并转发引用]\n> ou_child: /admin quoted only"}`
	event := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{Message: &larkim.EventMessage{
		MessageType: new("merge_forward"), Content: new(content),
	}}}
	result := PreGetTextMsg(context.Background(), event)
	if result.GetText() != "[合并转发引用]\n> ou_child: /admin quoted only\n" {
		t.Fatalf("forwarded ingress text = %q, want quoted text", result.GetText())
	}
	if result.Raw() != content {
		t.Fatalf("raw envelope changed: %q", result.Raw())
	}
}

func TestExpandForwardedEventSkipsOrdinaryAndMissingEvents(t *testing.T) {
	calls := 0
	lookup := func(context.Context, string) *larkim.GetMessageResp {
		calls++
		return nil
	}
	ordinary := forwardedEventFixture()
	ordinary.Event.Message.MessageType = new("text")
	ordinary.Event.Message.Content = new(`{"text":"event text stays authoritative"}`)
	for _, event := range []*larkim.P2MessageReceiveV1{nil, {}, {Event: &larkim.P2MessageReceiveV1Data{}}, ordinary} {
		got, err := expandForwardedEvent(context.Background(), event, lookup)
		if err != nil || got != event {
			t.Fatalf("ordinary/missing expansion = %p, %v; want original %p", got, err, event)
		}
	}
	if calls != 0 {
		t.Fatalf("ordinary/missing events queried Lark %d times", calls)
	}
}

func TestExpandForwardedEventFetchesOncePreservesOuterMetadata(t *testing.T) {
	event := forwardedEventFixture()
	before, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	items := forwardedItemsFixture()
	calls := 0
	got, err := expandForwardedEvent(context.Background(), event, func(ctx context.Context, id string) *larkim.GetMessageResp {
		calls++
		if id != "om_forward" {
			t.Errorf("lookup ID = %q", id)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 3*time.Second {
			t.Errorf("lookup deadline = %v, bounded = %v", deadline, ok)
		}
		return &larkim.GetMessageResp{Data: &larkim.GetMessageRespData{Items: items}}
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("merged lookup calls = %d, want 1", calls)
	}
	if got == event || got.Event == event.Event || got.Event.Message == event.Event.Message {
		t.Fatal("resolved event must clone all modified event/message containers")
	}
	after, _ := json.Marshal(event)
	if string(before) != string(after) {
		t.Fatalf("input event mutated: before=%s after=%s", before, after)
	}
	if got.Event.Sender != event.Event.Sender || got.EventV2Base != event.EventV2Base ||
		*got.Event.Message.MessageType != "merge_forward" ||
		got.Event.Message.MessageId != event.Event.Message.MessageId ||
		got.Event.Message.CreateTime != event.Event.Message.CreateTime ||
		got.Event.Message.ChatId != event.Event.Message.ChatId ||
		!reflect.DeepEqual(got.Event.Message.Mentions, event.Event.Message.Mentions) {
		t.Fatal("expansion changed outer sender, header, type, IDs, timestamps, or mentions")
	}
	var envelope struct {
		Content  string            `json:"content"`
		Text     string            `json:"forwarded_text"`
		Messages []*larkim.Message `json:"forwarded_messages"`
	}
	if err := json.Unmarshal([]byte(*got.Event.Message.Content), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Content != "Merged and Forwarded Message" || !strings.Contains(envelope.Text, "quoted /admin") ||
		!strings.Contains(envelope.Text, "ou_child") || strings.HasPrefix(envelope.Text, "/") {
		t.Fatalf("resolved envelope = %#v", envelope)
	}
	if !reflect.DeepEqual(envelope.Messages, items) {
		t.Fatal("resolved envelope did not preserve raw API items")
	}
	if text := PreGetTextMsg(context.Background(), got).GetText(); !strings.Contains(text, "quoted /admin") {
		t.Fatalf("resolved event not visible to message text processing: %q", text)
	}
}

func TestExpandForwardedEventRejectsFailedOrUnscopedLookup(t *testing.T) {
	tests := []struct {
		name     string
		response *larkim.GetMessageResp
	}{
		{"nil response", nil},
		{"API failure", &larkim.GetMessageResp{CodeError: larkcore.CodeError{Code: 230001, Msg: "denied"}}},
		{"nil data", &larkim.GetMessageResp{}},
		{"no items", &larkim.GetMessageResp{Data: &larkim.GetMessageRespData{}}},
		{"wrong root ID", &larkim.GetMessageResp{Data: &larkim.GetMessageRespData{Items: []*larkim.Message{{MessageId: new("om_other"), MsgType: new("merge_forward"), ChatId: new("oc_outer")}}}}},
		{"wrong root chat", &larkim.GetMessageResp{Data: &larkim.GetMessageRespData{Items: []*larkim.Message{{MessageId: new("om_forward"), MsgType: new("merge_forward"), ChatId: new("oc_other")}}}}},
		{"missing root chat", &larkim.GetMessageResp{Data: &larkim.GetMessageRespData{Items: []*larkim.Message{{MessageId: new("om_forward"), MsgType: new("merge_forward")}}}}},
		{"non-forward root", &larkim.GetMessageResp{Data: &larkim.GetMessageRespData{Items: []*larkim.Message{{MessageId: new("om_forward"), MsgType: new("text"), ChatId: new("oc_outer"), Body: &larkim.MessageBody{Content: new(`{"text":"wrong type"}`)}}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			got, err := expandForwardedEvent(context.Background(), forwardedEventFixture(), func(context.Context, string) *larkim.GetMessageResp {
				calls++
				return tt.response
			})
			if err == nil || got != nil || calls != 1 {
				t.Fatalf("failed lookup = %p, %v, calls=%d; want nil/error/1", got, err, calls)
			}
		})
	}
}

func TestExpandForwardedEventRejectsMissingOuterScopeWithoutLookup(t *testing.T) {
	for _, missing := range []string{"message ID", "chat ID"} {
		t.Run(missing, func(t *testing.T) {
			event := forwardedEventFixture()
			if missing == "message ID" {
				event.Event.Message.MessageId = nil
			} else {
				event.Event.Message.ChatId = nil
			}
			called := false
			got, err := expandForwardedEvent(context.Background(), event, func(context.Context, string) *larkim.GetMessageResp {
				called = true
				return nil
			})
			if err == nil || got != nil || called {
				t.Fatalf("missing scope expansion = %p, %v, called=%v", got, err, called)
			}
		})
	}
}

func forwardedEventFixture() *larkim.P2MessageReceiveV1 {
	return &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "event_outer"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: new("ou_outer")}},
			Message: &larkim.EventMessage{
				MessageId: new("om_forward"), ChatId: new("oc_outer"), ChatType: new("group"),
				MessageType: new("merge_forward"), CreateTime: new("1785398400123"),
				Content:  new(`{"content":"Merged and Forwarded Message"}`),
				Mentions: []*larkim.MentionEvent{{Key: new("@_user_1"), Name: new("outer mention"), Id: &larkim.UserId{OpenId: new("ou_mentioned")}}},
			},
		},
	}
}

func forwardedItemsFixture() []*larkim.Message {
	return []*larkim.Message{
		{MessageId: new("om_forward"), MsgType: new("merge_forward"), ChatId: new("oc_outer"), Body: &larkim.MessageBody{Content: new(`{"content":"Merged and Forwarded Message"}`)}},
		{MessageId: new("om_child"), UpperMessageId: new("om_forward"), MsgType: new("text"), ChatId: new("oc_source"), CreateTime: new("1785398300123"), Sender: &larkim.Sender{Id: new("ou_child")}, Body: &larkim.MessageBody{Content: new(`{"text":"quoted /admin"}`)}},
	}
}
