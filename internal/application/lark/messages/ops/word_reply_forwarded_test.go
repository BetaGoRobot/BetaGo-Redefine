package ops

import (
	"context"
	"errors"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db/query"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/xmodel"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xerror"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestWordReplySkipsForwardedHistoryBeforeRulesOrEffects(t *testing.T) {
	previousQuery := query.Q
	query.Q = nil
	t.Cleanup(func() { query.Q = previousQuery })
	permissionReads := 0
	previousModeration := getChatModerationPermission
	getChatModerationPermission = func(context.Context, string) (string, error) {
		permissionReads++
		return "all_members", nil
	}
	t.Cleanup(func() { getChatModerationPermission = previousModeration })
	op := &WordReplyMsgOperator{}
	for _, stage := range []struct {
		name string
		run  func(context.Context, *larkim.P2MessageReceiveV1, *xhandler.BaseMetaData) error
	}{{"PreRun", op.PreRun}, {"Run", op.Run}} {
		t.Run(stage.name, func(t *testing.T) {
			defer func() {
				if failure := recover(); failure != nil {
					t.Errorf("forwarded keyword reached rules DB or side effects before skip: %v", failure)
				}
			}()
			event := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{Message: &larkim.EventMessage{
				MessageType: new("merge_forward"), ChatType: new("group"), ChatId: new("oc_current"), MessageId: new("om_forward"),
				Content: new(`{"content":"Merged and Forwarded Message","forwarded_text":"[Quoted history]\n> author: magic-keyword-image-or-force-reply"}`),
			}}}
			meta := &xhandler.BaseMetaData{}
			if err := stage.run(context.Background(), event, meta); !errors.Is(err, xerror.ErrStageSkip) {
				t.Errorf("forwarded keyword stage = %v, want stage skip", err)
			}
			if meta.ForceReplyDirect || meta.LastReplyMessageID != "" || meta.SkipDone || len(meta.Extra) != 0 {
				t.Errorf("forwarded keyword mutated reply state: force=%v last=%q skipDone=%v extras=%v", meta.ForceReplyDirect, meta.LastReplyMessageID, meta.SkipDone, meta.Extra)
			}
		})
	}
	if permissionReads != 0 {
		t.Errorf("forwarded keyword performed %d moderation reads before skip", permissionReads)
	}
}

func TestWordReplyOrdinaryKeywordsRemainEligible(t *testing.T) {
	event := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{Message: &larkim.EventMessage{
		MessageType: new("text"), ChatType: new("p2p"), Content: new(`{"text":"ordinary keyword"}`),
	}}}
	if err := (&WordReplyMsgOperator{}).PreRun(context.Background(), event, &xhandler.BaseMetaData{}); err != nil {
		t.Fatalf("ordinary keyword precondition changed: %v", err)
	}
	for _, matchType := range []xmodel.WordMatchType{xmodel.MatchTypeFull, xmodel.MatchTypeSubStr, xmodel.MatchTypeRegex} {
		if !CheckQuoteKeywordMatch("ordinary keyword", "ordinary keyword", matchType) {
			t.Errorf("ordinary keyword no longer matches type %v", matchType)
		}
	}
	if task := buildKeywordReplyTask("ordinary keyword", &xmodel.ReplyNType{Reply: "normal task", ReplyType: xmodel.ReplyTypeText}); task == "" {
		t.Fatal("ordinary keyword no longer produces a reply task")
	}
}
