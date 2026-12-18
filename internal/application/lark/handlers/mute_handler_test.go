package handlers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/mutestate"
	redisdal "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/redis"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestMuteWritesStateWithoutSendingConfirmation(t *testing.T) {
	server := setupMuteHandlerRedis(t)
	sends := interceptMuteConfirmation(t)
	meta := &xhandler.BaseMetaData{ChatID: "oc_mute"}

	if err := Mute.Handle(context.Background(), nil, meta, MuteArgs{Time: "5m"}); err != nil {
		t.Fatalf("mute state write should succeed independently of output: %v", err)
	}
	if got, err := server.Get(MuteRedisKey(meta.ChatID)); err != nil || got != "1" {
		t.Fatalf("mute state = %q, %v", got, err)
	}
	if ttl := server.TTL(MuteRedisKey(meta.ChatID)); ttl != 5*time.Minute {
		t.Fatalf("mute TTL = %v, want 5m", ttl)
	}
	if *sends != 0 {
		t.Fatalf("mute sent %d confirmations, want zero", *sends)
	}
	if result, _ := meta.GetExtra("mute_result"); result != "已启用5m0s禁言" {
		t.Fatalf("internal result = %q", result)
	}
}

func TestMuteRedisFailureDoesNotReportSuccessOrSend(t *testing.T) {
	server := setupMuteHandlerRedis(t)
	server.SetError("state write unavailable")
	sends := interceptMuteConfirmation(t)
	meta := &xhandler.BaseMetaData{ChatID: "oc_mute"}
	if err := Mute.Handle(context.Background(), nil, meta, MuteArgs{}); err == nil {
		t.Fatal("Redis write error should be returned")
	}
	if result, _ := meta.GetExtra("mute_result"); result != "" {
		t.Fatalf("failed write reported success: %q", result)
	}
	if *sends != 0 {
		t.Fatalf("failed mute sent %d confirmations", *sends)
	}
}

func TestMuteToolDoesNotRecommendCancelToAnswer(t *testing.T) {
	desc := Mute.ToolSpec().Desc
	if strings.Contains(desc, "先尝试调用此函数取消禁言") {
		t.Fatalf("tool should preserve mute while answering mentions: %q", desc)
	}
}

func TestMuteSuppressesRemainingMentionedTurn(t *testing.T) {
	setupMuteHandlerRedis(t)
	interceptMuteConfirmation(t)
	ctx := mutestate.WithTrigger(context.Background(), mutestate.Trigger{
		ChatID: "oc_mute", MessageID: "om_mute", Mentioned: true,
	})
	copied := context.WithoutCancel(ctx)
	meta := &xhandler.BaseMetaData{ChatID: "oc_mute"}
	if err := Mute.Handle(copied, nil, meta, MuteArgs{}); err != nil {
		t.Fatal(err)
	}
	if err := mutestate.Check(ctx, meta.ChatID); !errors.Is(err, mutestate.ErrMuted) {
		t.Fatalf("successful mute allowed remaining mentioned turn: %v", err)
	}
}

func TestCancelMuteReturnsStateResultWithoutConfirmation(t *testing.T) {
	server := setupMuteHandlerRedis(t)
	server.Set(MuteRedisKey("oc_mute"), "1")
	sends := interceptMuteConfirmation(t)
	meta := &xhandler.BaseMetaData{ChatID: "oc_mute"}
	if err := Mute.Handle(context.Background(), nil, meta, MuteArgs{Cancel: true}); err != nil {
		t.Fatalf("successful cancellation should not depend on transport: %v", err)
	}
	if server.Exists(MuteRedisKey(meta.ChatID)) {
		t.Fatal("explicit cancellation kept mute state")
	}
	if result, _ := meta.GetExtra("mute_result"); result != "禁言已取消" {
		t.Fatalf("internal cancellation result = %q", result)
	}
	if *sends != 0 {
		t.Fatalf("cancel sent %d confirmations", *sends)
	}
}

func TestMuteRejectsNonPositiveDuration(t *testing.T) {
	server := setupMuteHandlerRedis(t)
	sends := interceptMuteConfirmation(t)
	for _, duration := range []string{"0s", "-1m"} {
		meta := &xhandler.BaseMetaData{ChatID: "oc_mute"}
		if err := Mute.Handle(context.Background(), nil, meta, MuteArgs{Time: duration}); err == nil {
			t.Errorf("invalid mute duration %q succeeded", duration)
		}
	}
	if server.Exists(MuteRedisKey("oc_mute")) || *sends != 0 {
		t.Fatal("invalid duration produced side effects")
	}
}

func setupMuteHandlerRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previous := redisdal.RedisClient
	redisdal.RedisClient = client
	t.Cleanup(func() {
		redisdal.RedisClient = previous
		_ = client.Close()
	})
	return server
}

func interceptMuteConfirmation(t *testing.T) *int {
	t.Helper()
	sends := new(int)
	previousReply, previousCreate := scheduleCompatReplyText, scheduleCompatCreateText
	scheduleCompatReplyText = func(context.Context, string, string, string, bool) (string, error) {
		(*sends)++
		return "", errors.New("confirmation transport unavailable")
	}
	scheduleCompatCreateText = func(context.Context, string, string, string) (string, error) {
		(*sends)++
		return "", errors.New("confirmation transport unavailable")
	}
	t.Cleanup(func() {
		scheduleCompatReplyText, scheduleCompatCreateText = previousReply, previousCreate
	})
	return sends
}
