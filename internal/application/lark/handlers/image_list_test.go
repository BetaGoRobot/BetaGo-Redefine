package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/runtimecontext"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db/model"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestImageGetParsesPage(t *testing.T) {
	for _, source := range []string{"cli", "tool"} {
		t.Run(source, func(t *testing.T) {
			var arg ImageGetArgs
			var err error
			if source == "cli" {
				arg, err = ImageGet.ParseCLI([]string{"--page=2"})
			} else {
				arg, err = ImageGet.ParseTool(`{"page":2}`)
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(arg)
			var fields map[string]int
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if fields["page"] != 2 {
				t.Fatalf("requested page was lost: %s", raw)
			}
		})
	}
}

type imageListStoreFake struct {
	items []*model.ReactImageMeterial
	err   error
	chat  string
}

func (s *imageListStoreFake) List(_ context.Context, chatID string) ([]*model.ReactImageMeterial, error) {
	s.chat = chatID
	return s.items, s.err
}

type imageListSend struct {
	chat, replyTo, kind, content, suffix string
}

type imageListSenderFake struct {
	calls []imageListSend
	err   error
}

func (s *imageListSenderFake) Send(_ context.Context, chat, replyTo, kind, content, suffix string) (string, error) {
	s.calls = append(s.calls, imageListSend{chat, replyTo, kind, content, suffix})
	if s.err != nil {
		return "", s.err
	}
	return fmt.Sprintf("om_sent_%d", len(s.calls)), nil
}

func imageListEvent() *larkim.P2MessageReceiveV1 {
	chat, msg := "oc_list", "om_request"
	return &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{
		Message: &larkim.EventMessage{ChatId: &chat, MessageId: &msg},
	}}
}

func TestImageGetSendsNativeStickerAndImage(t *testing.T) {
	store := &imageListStoreFake{items: []*model.ReactImageMeterial{
		{GuildID: "oc_list", FileID: "v3_received_sticker", Type: "sticker"},
		{GuildID: "oc_list", FileID: "img_uploaded", Type: "image"},
		{GuildID: "oc_other", FileID: "private_sticker", Type: "sticker"},
	}}
	sender := &imageListSenderFake{}
	h := imageGetHandler{store: store, sender: sender}
	meta := &xhandler.BaseMetaData{}
	if err := h.Handle(context.Background(), imageListEvent(), meta, ImageGetArgs{}); err != nil {
		t.Fatal(err)
	}
	if store.chat != "oc_list" || len(sender.calls) != 3 {
		t.Fatalf("wrong scope or output count: chat=%s calls=%+v", store.chat, sender.calls)
	}
	seen := map[string]string{}
	for _, call := range sender.calls {
		if call.chat != "oc_list" || call.replyTo != "om_request" || strings.Contains(call.content, "![") {
			t.Fatalf("wrong recipient or image Markdown: %+v", call)
		}
		var payload map[string]string
		if err := json.Unmarshal([]byte(call.content), &payload); err != nil {
			t.Fatal(err)
		}
		switch call.kind {
		case "sticker":
			if len(payload) != 1 || payload["file_key"] != "v3_received_sticker" {
				t.Fatalf("sticker must retain its file_key: %+v", payload)
			}
			seen["sticker"] = payload["file_key"]
		case "image":
			if len(payload) != 1 || payload["image_key"] != "img_uploaded" {
				t.Fatalf("image must retain its image_key: %+v", payload)
			}
			seen["image"] = payload["image_key"]
		case "text":
			if !strings.Contains(payload["text"], "2") {
				t.Fatalf("missing total in receipt: %+v", payload)
			}
		default:
			t.Fatalf("unexpected output type: %s", call.kind)
		}
	}
	if len(seen) != 2 || ImageGet.ToolSpec().Result(meta) == "" {
		t.Fatalf("native output or tool receipt missing: %+v", seen)
	}
}

func TestImageGetSendsOnlyRequestedPage(t *testing.T) {
	store := &imageListStoreFake{}
	// Match the reported incident: 156 stored stickers, supplied in reverse order.
	for i := 155; i >= 0; i-- {
		store.items = append(store.items, &model.ReactImageMeterial{
			GuildID: "oc_list", FileID: fmt.Sprintf("v3_%03d", i), Type: "sticker",
		})
	}
	sender := &imageListSenderFake{}
	h := imageGetHandler{store: store, sender: sender}
	arg, err := h.ParseTool(`{"page":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Handle(context.Background(), imageListEvent(), &xhandler.BaseMetaData{}, arg); err != nil {
		t.Fatal(err)
	}
	if len(sender.calls) != 6 {
		t.Fatalf("one page must send five assets and one receipt, got %d", len(sender.calls))
	}
	suffixes := map[string]bool{}
	for i, call := range sender.calls[:5] {
		var payload map[string]string
		_ = json.Unmarshal([]byte(call.content), &payload)
		if call.kind != "sticker" || payload["file_key"] != fmt.Sprintf("v3_%03d", i+5) {
			t.Fatalf("unstable or incorrect second page: %+v", call)
		}
		if suffixes[call.suffix] {
			t.Fatal("different assets must not share a deduplication suffix")
		}
		suffixes[call.suffix] = true
	}
	var receipt map[string]string
	_ = json.Unmarshal([]byte(sender.calls[5].content), &receipt)
	for _, want := range []string{"156", "2/32", "/image get --page=3"} {
		if !strings.Contains(receipt["text"], want) {
			t.Fatalf("receipt must include %q: %s", want, receipt["text"])
		}
	}
	first := append([]imageListSend(nil), sender.calls...)
	sender.calls = nil
	if err := h.Handle(context.Background(), imageListEvent(), nil, arg); err != nil {
		t.Fatal(err)
	}
	for i := range first {
		if first[i].suffix != sender.calls[i].suffix {
			t.Fatal("retry must retain provider deduplication IDs")
		}
	}
}

func TestImageGetEmptyAndOutOfRange(t *testing.T) {
	for _, count := range []int{0, 1} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			store := &imageListStoreFake{}
			if count > 0 {
				store.items = []*model.ReactImageMeterial{{GuildID: "oc_list", Type: "sticker", FileID: "v3_one"}}
			}
			sender := &imageListSenderFake{}
			h := imageGetHandler{store: store, sender: sender}
			arg, err := h.ParseTool(fmt.Sprintf(`{"page":%d}`, math.MaxInt))
			if err != nil {
				t.Fatal(err)
			}
			if err := h.Handle(context.Background(), imageListEvent(), nil, arg); err != nil {
				t.Fatal(err)
			}
			if len(sender.calls) != 1 || sender.calls[0].kind != "text" {
				t.Fatalf("empty/out-of-range list must have a readable response: %+v", sender.calls)
			}
		})
	}
}

func TestImageGetSuppressionAndErrors(t *testing.T) {
	wantErr := errors.New("provider unavailable")
	for _, scenario := range []string{"suppressed", "load", "send", "missing_chat"} {
		t.Run(scenario, func(t *testing.T) {
			store := &imageListStoreFake{items: []*model.ReactImageMeterial{{GuildID: "oc_list", Type: "sticker", FileID: "v3_one"}}}
			sender := &imageListSenderFake{}
			h := imageGetHandler{store: store, sender: sender}
			ctx := context.Background()
			event := imageListEvent()
			switch scenario {
			case "suppressed":
				ctx = runtimecontext.WithCapabilityExecution(ctx, "image_get")
			case "load":
				store.err = wantErr
			case "send":
				sender.err = wantErr
			case "missing_chat":
				event = nil
			}
			err := h.Handle(ctx, event, nil, ImageGetArgs{})
			if scenario == "suppressed" {
				if err != nil || len(sender.calls) > 0 || store.chat != "" {
					t.Fatalf("suppressed execution performed work: err=%v calls=%+v", err, sender.calls)
				}
				return
			}
			if err == nil {
				t.Fatal("failure must not be reported as a successful empty list")
			}
			if scenario != "missing_chat" && !errors.Is(err, wantErr) {
				t.Fatalf("original error lost: %v", err)
			}
			wantCalls := 0
			if scenario == "send" {
				wantCalls = 1
			}
			if len(sender.calls) != wantCalls {
				t.Fatalf("failure triggered a fallback/retry send: %+v", sender.calls)
			}
		})
	}
}

func TestImageGetRejectsInvalidPage(t *testing.T) {
	for _, input := range []string{"--page=bad", "--page=-1", "--page=0", "--page="} {
		if _, err := ImageGet.ParseCLI([]string{input}); err == nil {
			t.Errorf("ParseCLI(%q) must reject an invalid page", input)
		}
	}
	for _, input := range []string{`{"page":-1}`, `{"page":"bad"}`, `{"page":0}`, `{"page":1.5}`} {
		if _, err := ImageGet.ParseTool(input); err == nil {
			t.Errorf("ParseTool(%q) must reject an invalid page", input)
		}
	}
}
