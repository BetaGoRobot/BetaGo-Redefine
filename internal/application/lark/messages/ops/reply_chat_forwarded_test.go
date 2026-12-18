package ops

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/handlers"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/lark_dal/larkmsg"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/larkforward"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestReplyChatForwardedHistoryCannotSetCLIFlags(t *testing.T) {
	for _, chatType := range []string{"p2p", "group"} {
		for _, flag := range []string{"--c", "--r"} {
			t.Run(chatType+"/"+flag, func(t *testing.T) {
				textContent, _ := json.Marshal(map[string]string{"text": "hello " + flag + " ignored"})
				bundle, err := larkforward.Parse("om_forward", []*larkim.Message{
					{MessageId: new("om_forward"), MsgType: new(larkforward.Type)},
					{MessageId: new("om_child"), UpperMessageId: new("om_forward"), MsgType: new("text"), Body: &larkim.MessageBody{Content: new(string(textContent))}},
				})
				if err != nil {
					t.Fatal(err)
				}
				quoted, err := bundle.Text()
				if err != nil {
					t.Fatal(err)
				}
				content, err := json.Marshal(larkforward.Content{Content: "Merged and Forwarded Message", Text: quoted, Messages: bundle.Items})
				if err != nil {
					t.Fatal(err)
				}
				event := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{Message: &larkim.EventMessage{
					MessageType: new(larkforward.Type), ChatType: new(chatType), Content: new(string(content)),
				}}}
				args := replyChatCLIArgs(context.Background(), event)
				parsed, err := handlers.Chat.ParseCLI(args)
				if err != nil {
					t.Fatal(err)
				}
				if parsed.NoContext || parsed.Reason || parsed.Input != "" || len(args) != 0 {
					t.Fatalf("quoted history became current CLI input: args=%q parsed=%#v", args, parsed)
				}
				if *event.Event.Message.Content != string(content) || !strings.Contains(larkmsg.PreGetTextMsg(context.Background(), event).GetText(), "hello "+flag+" ignored") {
					t.Fatal("forwarded event text changed while excluding CLI authority")
				}
			})
		}
	}
}

func TestReplyChatOrdinaryCLIFlagsRemainSupported(t *testing.T) {
	event := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{Message: &larkim.EventMessage{
		MessageType: new("text"), Content: new(`{"text":"@Bot --c --r ordinary input"}`),
	}}}
	args := replyChatCLIArgs(context.Background(), event)
	parsed, err := handlers.Chat.ParseCLI(args)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.NoContext || !parsed.Reason || strings.TrimSpace(parsed.Input) != "ordinary input" {
		t.Fatalf("ordinary chat CLI arguments changed: args=%q parsed=%#v", args, parsed)
	}
}
