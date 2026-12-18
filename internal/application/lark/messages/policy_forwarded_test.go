package messages

import (
	"context"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/messages/ops"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
)

func TestMessageStagePolicyTreatsForwardedCommandsAsQuotedHistory(t *testing.T) {
	restore := stubMessagePolicyModeration("all_members", nil)
	defer restore()
	event := testPolicyMessageEvent("group", "", false)
	event.Event.Message.MessageType = new("merge_forward")
	event.Event.Message.Content = new(`{"content":"Merged and Forwarded Message","forwarded_text":"Quoted conversation\n> @Bot /help -- historical command"}`)
	meta := &xhandler.BaseMetaData{ChatID: "oc_chat", OpenID: "ou_actor"}
	filter := newMessageStageFilter()
	if filter(context.Background(), &ops.CommandOperator{}, event, meta) {
		t.Fatal("quoted command activated the command stage")
	}
	if meta.IsCommandMarked() {
		t.Fatal("quoted command marked the outer event as a command")
	}
	if !filter(context.Background(), &ops.ChatMsgOperator{}, event, meta) {
		t.Fatal("quoted command suppressed ambient conversation handling")
	}
}
