package ratelimit

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/intent"
)

func TestDeciderIntentThresholdBoundaries(t *testing.T) {
	s, rdb := setupTestRedis(t)
	t.Cleanup(s.Close)
	t.Cleanup(func() { _ = rdb.Close() })

	for _, tc := range []struct {
		name      string
		provider  func(context.Context, string, string) int
		threshold int
	}{
		{name: "missing_provider", threshold: 90},
		{name: "zero_provider", provider: func(context.Context, string, string) int { return 0 }, threshold: 90},
		{name: "negative_provider", provider: func(context.Context, string, string) int { return -1 }, threshold: 90},
		{name: "lower_override", provider: func(context.Context, string, string) int { return 80 }, threshold: 80},
		{name: "higher_override", provider: func(context.Context, string, string) int { return 95 }, threshold: 95},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decider := NewDecider(NewSmartRateLimiter(DefaultConfig(), rdb))
			decider.intentReplyThreshold = tc.provider
			decider.intentFallbackRate = func(context.Context, string, string) int { return 0 }
			decider.randomFloat64 = func() float64 { return 0 }

			for _, score := range []int{tc.threshold - 1, tc.threshold} {
				t.Run("score_"+strconv.Itoa(score), func(t *testing.T) {
					decision := decider.DecideIntentReply(context.Background(), t.Name(), "ou_actor", &intent.IntentAnalysis{
						IntentType:      intent.IntentTypeChat,
						NeedReply:       true,
						ReplyMode:       intent.ReplyModePassiveReply,
						ReplyConfidence: score,
						UserWillingness: score,
						InterruptRisk:   100 - score,
					})
					if wantAllowed := score >= tc.threshold; decision.Allowed != wantAllowed {
						t.Fatalf("Allowed = %v, want %v for passive score %d: %s", decision.Allowed, wantAllowed, score, decision.Reason)
					}
					if !strings.Contains(decision.Reason, "threshold: "+strconv.Itoa(tc.threshold)) {
						t.Fatalf("expected threshold %d in decision reason: %s", tc.threshold, decision.Reason)
					}
					if decision.TriggerType != TriggerTypeIntent {
						t.Fatalf("TriggerType = %q, want %q", decision.TriggerType, TriggerTypeIntent)
					}
				})
			}
		})
	}
}

func TestDeciderDirectReplyBypassesIntentThreshold(t *testing.T) {
	s, rdb := setupTestRedis(t)
	t.Cleanup(s.Close)
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	limiter := NewSmartRateLimiter(&Config{
		MaxMessagesPerHour:  1,
		MaxMessagesPerDay:   1,
		CooldownBaseSeconds: 1,
		MaxCooldownSeconds:  10,
		BurstThreshold:      100,
	}, rdb)
	limiter.Record(ctx, "oc_chat", TriggerTypeIntent)
	if allowed, _ := limiter.Allow(ctx, "oc_chat", TriggerTypeIntent); allowed {
		t.Fatal("expected passive rate budget to be exhausted")
	}

	decider := NewDecider(limiter)
	decider.intentReplyThreshold = func(context.Context, string, string) int {
		t.Fatal("direct reply must bypass the passive intent threshold")
		return 90
	}
	decider.intentFallbackRate = func(context.Context, string, string) int {
		t.Fatal("direct reply must bypass probabilistic fallback")
		return 0
	}
	decision := decider.DecideIntentReply(ctx, "oc_chat", "ou_actor", &intent.IntentAnalysis{
		IntentType:      intent.IntentTypeChat,
		NeedReply:       true,
		ReplyMode:       intent.ReplyModeDirect,
		ReplyConfidence: 0,
	})
	if !decision.Allowed {
		t.Fatalf("direct reply rejected: %s", decision.Reason)
	}
	if decision.TriggerType != TriggerTypeMention {
		t.Fatalf("TriggerType = %q, want %q", decision.TriggerType, TriggerTypeMention)
	}
}
