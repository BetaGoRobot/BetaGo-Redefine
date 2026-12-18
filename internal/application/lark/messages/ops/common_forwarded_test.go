package ops

import (
	"context"
	"errors"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xerror"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestForwardedSlashCommandDoesNotPassCommandPrecondition(t *testing.T) {
	event := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{Message: &larkim.EventMessage{
		MessageType: new("merge_forward"),
		Content:     new(`{"content":"Merged and Forwarded Message","forwarded_text":"Quoted conversation\n> @Bot /help -- historical command"}`),
	}}}
	if isCommandMessage(context.Background(), event) {
		t.Fatal("quoted command classified as executable")
	}
	if err := requireCommand(context.Background(), "command", event); !errors.Is(err, xerror.ErrStageSkip) {
		t.Fatalf("command precondition = %v, want stage skip", err)
	}
	if err := skipIfCommand(context.Background(), "chat", event); err != nil {
		t.Fatalf("quoted command suppressed chat stage: %v", err)
	}
}
