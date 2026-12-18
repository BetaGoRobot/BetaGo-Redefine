package messages

import (
	"context"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/messages/ops"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/mutestate"
	infraConfig "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	redisdal "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/redis"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
	"github.com/alicebob/miniredis/v2"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/redis/go-redis/v9"
)

func TestMessageStagePolicySkipsCommandInRestrictedGroup(t *testing.T) {
	restore := stubMessagePolicyModeration("only_owner", nil)
	defer restore()

	event := testPolicyMessageEvent("group", "/help", false)
	meta := &xhandler.BaseMetaData{ChatID: "oc_chat", OpenID: "ou_actor"}
	filter := newMessageStageFilter()

	if filter(context.Background(), &ops.RecordMsgOperator{}, event, meta) != true {
		t.Fatal("record stage should remain allowed")
	}
	if filter(context.Background(), &ops.ReactMsgOperator{}, event, meta) != true {
		t.Fatal("reaction stage should remain allowed")
	}
	if filter(context.Background(), &ops.CommandOperator{}, event, meta) != false {
		t.Fatal("command stage should be filtered in restricted group")
	}
}

func TestMessageStagePolicyAllowsCommandInOpenGroup(t *testing.T) {
	restore := stubMessagePolicyModeration("all_members", nil)
	defer restore()

	event := testPolicyMessageEvent("group", "/help", false)
	meta := &xhandler.BaseMetaData{ChatID: "oc_chat", OpenID: "ou_actor"}
	filter := newMessageStageFilter()

	if filter(context.Background(), &ops.CommandOperator{}, event, meta) != true {
		t.Fatal("command stage should be allowed in open group")
	}
	if filter(context.Background(), &ops.ChatMsgOperator{}, event, meta) != false {
		t.Fatal("chat stage should be filtered for command messages")
	}
}

func TestMessageStagePolicySkipsAmbientRepliesInRestrictedGroupButKeepsReaction(t *testing.T) {
	restore := stubMessagePolicyModeration("moderator_list", nil)
	defer restore()

	event := testPolicyMessageEvent("group", "hello", false)
	meta := &xhandler.BaseMetaData{ChatID: "oc_chat", OpenID: "ou_actor"}
	filter := newMessageStageFilter()

	if filter(context.Background(), &ops.ReactMsgOperator{}, event, meta) != true {
		t.Fatal("reaction stage should remain allowed")
	}
	if filter(context.Background(), &ops.RepeatMsgOperator{}, event, meta) != false {
		t.Fatal("repeat stage should be filtered in restricted group")
	}
	if filter(context.Background(), &ops.WordReplyMsgOperator{}, event, meta) != false {
		t.Fatal("word reply stage should be filtered in restricted group")
	}
	if filter(context.Background(), &ops.ChatMsgOperator{}, event, meta) != false {
		t.Fatal("chat stage should be filtered in restricted group")
	}
}

func TestMessageStagePolicyAllowsP2PReplyButSkipsAmbientChat(t *testing.T) {
	restore := stubMessagePolicyModeration("all_members", nil)
	defer restore()

	event := testPolicyMessageEvent("p2p", "hello", false)
	meta := &xhandler.BaseMetaData{ChatID: "oc_chat", OpenID: "ou_actor"}
	filter := newMessageStageFilter()

	if filter(context.Background(), &ops.ReplyChatOperator{}, event, meta) != true {
		t.Fatal("reply chat stage should be allowed for p2p")
	}
	if filter(context.Background(), &ops.ChatMsgOperator{}, event, meta) != false {
		t.Fatal("ambient chat stage should be filtered for p2p")
	}
}

func TestMessageStagePolicyMuteSkipsEveryOutputStageWithoutBotMention(t *testing.T) {
	server := setupMessagePolicyRedis(t)
	server.Set(mutestate.RedisKey("oc_chat"), "1")
	restore := stubMessagePolicyModeration("all_members", nil)
	defer restore()
	messagePolicyMuteCheck = mutestate.Check

	for _, test := range []struct {
		name, text   string
		mentionOther bool
	}{
		{name: "ambient", text: "hello"},
		{name: "command", text: "/help"},
		{name: "mention another user", text: "hello", mentionOther: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := testPolicyMessageEvent("group", test.text, test.mentionOther)
			if test.mentionOther {
				otherID := "ou_another_bot"
				event.Event.Message.Mentions[0].Id.OpenId = &otherID
			}
			ctx := (&MessageHandler{}).contextForEvent(context.Background(), event)
			meta := &xhandler.BaseMetaData{ChatID: "oc_chat"}
			for _, stage := range []xhandler.Stage[larkim.P2MessageReceiveV1, xhandler.BaseMetaData]{
				&ops.CommandOperator{}, &ops.ReplyChatOperator{}, &ops.ChatMsgOperator{},
				&ops.IntentRecognizeOperator{}, &ops.RepeatMsgOperator{}, &ops.WordReplyMsgOperator{},
			} {
				if allowMessageStage(ctx, stage, event, meta) {
					t.Errorf("muted request allowed output stage %T", stage)
				}
			}
			for _, stage := range []xhandler.Stage[larkim.P2MessageReceiveV1, xhandler.BaseMetaData]{
				&ops.RecordMsgOperator{}, &ops.ReactMsgOperator{},
			} {
				if !allowMessageStage(ctx, stage, event, meta) {
					t.Errorf("muted request denied non-output stage %T", stage)
				}
			}
		})
	}
}

func TestMessageStagePolicyMuteLookupErrorsFailClosed(t *testing.T) {
	server := setupMessagePolicyRedis(t)
	server.SetError("mute lookup failed")
	restore := stubMessagePolicyModeration("all_members", nil)
	defer restore()
	messagePolicyMuteCheck = mutestate.Check
	event := testPolicyMessageEvent("group", "hello", true)
	ctx := (&MessageHandler{}).contextForEvent(context.Background(), event)
	meta := &xhandler.BaseMetaData{ChatID: "oc_chat"}
	if allowMessageStage(ctx, &ops.ReplyChatOperator{}, event, meta) {
		t.Fatal("mute lookup failure allowed mentioned reply")
	}
	if !allowMessageStage(ctx, &ops.ReactMsgOperator{}, event, meta) {
		t.Fatal("mute lookup failure blocked reaction")
	}
}

func TestMessageStagePolicyMentionAllowsOnlyCurrentTurnWithoutUnmuting(t *testing.T) {
	server := setupMessagePolicyRedis(t)
	server.Set(mutestate.RedisKey("oc_chat"), "1")
	restore := stubMessagePolicyModeration("all_members", nil)
	defer restore()
	messagePolicyMuteCheck = mutestate.Check
	event := testPolicyMessageEvent("group", "hello", true)
	ctx := (&MessageHandler{}).contextForEvent(context.Background(), event)
	meta := &xhandler.BaseMetaData{ChatID: "oc_chat"}
	if !allowMessageStage(ctx, &ops.ReplyChatOperator{}, event, meta) {
		t.Fatal("true bot mention should allow the direct reply stage")
	}
	if !server.Exists(mutestate.RedisKey("oc_chat")) {
		t.Fatal("mentioned reply cleared the chat mute")
	}
	mutestate.SuppressCurrent(ctx)
	if allowMessageStage(ctx, &ops.ReplyChatOperator{}, event, meta) {
		t.Fatal("same-turn mute suppression must override the mention")
	}
	if !allowMessageStage(ctx, &ops.ReactMsgOperator{}, event, meta) {
		t.Fatal("same-turn mute suppression must preserve reactions")
	}
	ambient := testPolicyMessageEvent("group", "next message", false)
	next := (&MessageHandler{}).contextForEvent(context.Background(), ambient)
	if allowMessageStage(next, &ops.ChatMsgOperator{}, ambient, &xhandler.BaseMetaData{ChatID: "oc_chat"}) {
		t.Fatal("mention bypass leaked into the next nonmentioned request")
	}
}

func TestContextForEventBindsOnlyActualBotMention(t *testing.T) {
	setupMessagePolicyRedis(t)
	for _, test := range []struct {
		name        string
		mentionID   string
		wantMention bool
	}{
		{name: "no mention"},
		{name: "other user", mentionID: "ou_other"},
		{name: "this bot", mentionID: "ou_bot", wantMention: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := testPolicyMessageEvent("group", "hello", test.mentionID != "")
			if test.mentionID != "" {
				event.Event.Message.Mentions[0].Id.OpenId = &test.mentionID
			}
			ctx := (&MessageHandler{}).contextForEvent(context.Background(), event)
			trigger, ok := mutestate.TriggerFromContext(ctx)
			if !ok || trigger.ChatID != "oc_chat" || trigger.MessageID != "om_test" || trigger.Mentioned != test.wantMention {
				t.Fatalf("trusted ingress trigger = %#v, %v", trigger, ok)
			}
		})
	}
}

func setupMessagePolicyRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previous := redisdal.RedisClient
	redisdal.RedisClient = client
	cfg := infraConfig.Get()
	previousLark := cfg.LarkConfig
	cfg.LarkConfig = &infraConfig.LarkConfig{AppID: "cli_mute_test", BotOpenID: "ou_bot"}
	t.Cleanup(func() {
		redisdal.RedisClient = previous
		cfg.LarkConfig = previousLark
		_ = client.Close()
	})
	return server
}

func stubMessagePolicyModeration(permission string, err error) func() {
	original := messagePolicyModerationPermission
	originalMuteCheck := messagePolicyMuteCheck
	messagePolicyMuteCheck = func(context.Context, string) error { return nil }
	messagePolicyModerationPermission = func(context.Context, string) (string, error) {
		return permission, err
	}
	return func() {
		messagePolicyModerationPermission = original
		messagePolicyMuteCheck = originalMuteCheck
	}
}

func testPolicyMessageEvent(chatType, text string, mentioned bool) *larkim.P2MessageReceiveV1 {
	chatID := "oc_chat"
	openID := "ou_actor"
	msgID := "om_test"
	msgType := larkim.MsgTypeText
	content := `{"text":"` + text + `"}`
	event := &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: &larkim.EventMessage{
				ChatId:      &chatID,
				ChatType:    &chatType,
				MessageId:   &msgID,
				MessageType: &msgType,
				Content:     &content,
			},
			Sender: &larkim.EventSender{
				SenderId: &larkim.UserId{
					OpenId: &openID,
				},
			},
		},
	}
	if mentioned {
		botOpenID := "ou_bot"
		name := "Bot"
		key := "@_user_1"
		event.Event.Message.Mentions = []*larkim.MentionEvent{{
			Id:   &larkim.UserId{OpenId: &botOpenID},
			Name: &name,
			Key:  &key,
		}}
	}
	return event
}
