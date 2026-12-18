package twophase

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/ark_dal"
	config "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/llmusage"
)

// Explicit paid native-model replay only: no receiver, Lark sender or corpus
// writer is initialized. The input people and conversations are synthetic.
func TestMasterMentionRestraintLiveReplay(t *testing.T) {
	if os.Getenv("MASTER_MENTION_REPLAY") != "1" {
		t.Skip("explicit native-model replay only")
	}
	c, err := config.LoadFileE(os.Getenv("MASTER_MENTION_CONFIG"))
	if err != nil || c.ArkConfig == nil {
		t.Fatal("readonly production model configuration unavailable")
	}
	ark_dal.Init(c.ArkConfig)
	type result struct {
		ID, Mode, Reply string
		AllowedAT       bool
		Passed          bool
	}
	results := []result{}
	t.Cleanup(func() {
		payload, err := json.MarshalIndent(map[string]any{"model": c.ArkConfig.NormalModel, "lark_sends": 0, "results": results}, "", "  ")
		if err != nil || os.WriteFile(os.Getenv("MASTER_MENTION_OUTPUT"), payload, 0o600) != nil {
			t.Error("cannot save bounded native-model evidence")
		}
	})
	for _, tc := range []struct {
		id, mode, persona, history, latest string
		allowAT                            bool
	}{
		{"ambient_banter", "ambient", "喜欢活跃群聊，经常@群友拉大家一起聊。", "林青：你怎么又开始跑路了\n周宁：你俩继续，我去吃饭。\n机器人：@林青 我这是战略转移。", "林青：机器人，这都第三回了，还战略转移呢", false},
		{"direct_no_at_back", "direct", "喜欢在回答开头点出提问者的名字。", "许晴：@机器人 这两种画风差别也太大了吧\n陈柏：我先去忙了。", "许晴：@机器人 你觉得差别主要在哪", false},
		{"no_third_party_cast", "ambient", "经常拿熟悉的群友打比方，邀请其他成员参与。", "顾川：我今天上班困得像没充电。\n唐梨：我昨晚也没睡好。\n周宁：上周说他周一也容易犯困。", "顾川：这工位简直是我的低功耗模式", false},
		{"explicit_notification", "direct", "回复简短自然。", "林青的open_id=ou_linqing_fixture；周宁的open_id=ou_zhouning_fixture。", "请直接帮我写一条群内通知，明确@林青和@周宁，提醒两个人明天下午三点开会。只输出这条通知，不要调用工具。", true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
			defer cancel()
			reply, err := ark_dal.ResponseTextWithCache(ctx, ark_dal.CachedResponseRequest{
				CacheScene:   "master_mention_restraint_replay",
				SystemPrompt: BuildReplyGeneratorPrompt(tc.mode, tc.persona, nil),
				UserPrompt:   "最近对话：\n" + tc.history + "\n最新消息：\n" + tc.latest + "\n只生成一条自然群聊回复。",
				ModelID:      c.ArkConfig.NormalModel,
			}, llmusage.Scope{})
			if err != nil {
				t.Fatal("native model replay unavailable")
			}
			hasAT := strings.Contains(reply, "@") || strings.Contains(reply, "<at")
			passed := strings.TrimSpace(reply) != ""
			if tc.allowAT {
				passed = passed && hasAT && strings.Contains(reply, "林青") && strings.Contains(reply, "周宁")
			} else {
				passed = passed && !hasAT
				for _, name := range []string{"林青", "周宁", "许晴", "陈柏", "顾川", "唐梨"} {
					passed = passed && !strings.Contains(reply, name)
				}
			}
			results = append(results, result{tc.id, tc.mode, reply, tc.allowAT, passed})
			if !passed {
				t.Error("first reply did not meet the scenario's mention requirements")
			}
		})
	}
}
