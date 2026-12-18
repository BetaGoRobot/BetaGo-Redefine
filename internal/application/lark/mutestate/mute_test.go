package mutestate

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	redisdal "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/redis"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestCheckMuteRequiresTrustedMatchingBotMention(t *testing.T) {
	server := setupMuteRedis(t)
	server.Set(RedisKey("oc_muted"), "1")
	for _, test := range []struct {
		name      string
		trigger   *Trigger
		chatID    string
		wantMuted bool
	}{
		{name: "background", chatID: "oc_muted", wantMuted: true},
		{name: "not mentioned", trigger: &Trigger{ChatID: "oc_muted", MessageID: "om_1"}, chatID: "oc_muted", wantMuted: true},
		{name: "matching mention", trigger: &Trigger{ChatID: "oc_muted", MessageID: "om_1", Mentioned: true}, chatID: "oc_muted"},
		{name: "mention in other chat", trigger: &Trigger{ChatID: "oc_other", MessageID: "om_1", Mentioned: true}, chatID: "oc_muted", wantMuted: true},
		{name: "other chat remains unmuted", chatID: "oc_other"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			if test.trigger != nil {
				ctx = WithTrigger(ctx, *test.trigger)
			}
			err := Check(ctx, test.chatID)
			if errors.Is(err, ErrMuted) != test.wantMuted || (!test.wantMuted && err != nil) {
				t.Fatalf("Check() = %v, want muted=%v", err, test.wantMuted)
			}
		})
	}
	if !server.Exists(RedisKey("oc_muted")) {
		t.Fatal("mention globally removed mute state")
	}
}

func TestCheckMuteReadsFreshStateAndExpiry(t *testing.T) {
	server := setupMuteRedis(t)
	ctx := WithTrigger(context.Background(), Trigger{ChatID: "oc_muted", MessageID: "om_1"})
	if err := Check(ctx, "oc_muted"); err != nil {
		t.Fatal(err)
	}
	server.Set(RedisKey("oc_muted"), "1")
	server.SetTTL(RedisKey("oc_muted"), time.Minute)
	if err := Check(ctx, "oc_muted"); !errors.Is(err, ErrMuted) {
		t.Fatalf("new mute did not block existing request: %v", err)
	}
	server.FastForward(time.Minute)
	if err := Check(ctx, "oc_muted"); err != nil {
		t.Fatalf("expired mute remained cached: %v", err)
	}
}

func TestSuppressCurrentSharedByCopiedContextsAndOverridesMention(t *testing.T) {
	server := setupMuteRedis(t)
	trigger := Trigger{ChatID: "oc_muted", MessageID: "om_1", Mentioned: true}
	ctx := WithTrigger(context.Background(), trigger)
	copied, cancel := context.WithCancel(ctx)
	defer cancel()
	if got, ok := TriggerFromContext(copied); !ok || got != trigger {
		t.Fatalf("trigger = %#v, %v", got, ok)
	}
	SuppressCurrent(copied)
	for _, current := range []context.Context{ctx, copied, context.WithoutCancel(copied)} {
		if err := Check(current, "oc_muted"); !errors.Is(err, ErrMuted) {
			t.Fatalf("suppressed @ turn allowed output: %v", err)
		}
	}
	if server.Exists(RedisKey("oc_muted")) {
		t.Fatal("per-turn suppression should not create Redis state")
	}
	if err := Check(ctx, "oc_other"); err != nil {
		t.Fatalf("turn suppression leaked across chats: %v", err)
	}
	next := WithTrigger(context.Background(), Trigger{ChatID: "oc_muted", MessageID: "om_2", Mentioned: true})
	if err := Check(next, "oc_muted"); err != nil {
		t.Fatalf("turn suppression leaked into next request: %v", err)
	}
}

func TestCheckMuteLookupFailureRejectsEvenMention(t *testing.T) {
	server := setupMuteRedis(t)
	server.SetError("mute read unavailable")
	ctx := WithTrigger(context.Background(), Trigger{ChatID: "oc_muted", Mentioned: true})
	if err := Check(ctx, "oc_muted"); err == nil {
		t.Fatal("lookup failure allowed mentioned output")
	}
}

func TestSuppressCurrentDuringLookupOverridesMention(t *testing.T) {
	server := setupMuteRedis(t)
	server.Set(RedisKey("oc_muted"), "1")
	hook := muteLookupBarrier{lookedUp: make(chan struct{}), resume: make(chan struct{})}
	redisdal.RedisClient.AddHook(hook)
	ctx := WithTrigger(context.Background(), Trigger{ChatID: "oc_muted", Mentioned: true})
	result := make(chan error, 1)
	go func() { result <- Check(ctx, "oc_muted") }()
	select {
	case <-hook.lookedUp:
	case <-time.After(5 * time.Second):
		close(hook.resume)
		t.Fatal("mute lookup did not reach barrier")
	}
	SuppressCurrent(ctx)
	close(hook.resume)
	if err := <-result; !errors.Is(err, ErrMuted) {
		t.Fatalf("suppression introduced during lookup allowed mentioned output: %v", err)
	}
}

type muteLookupBarrier struct {
	lookedUp, resume chan struct{}
}

func (h muteLookupBarrier) DialHook(next redis.DialHook) redis.DialHook {
	return next
}

func (h muteLookupBarrier) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if cmd.Name() == "exists" {
			close(h.lookedUp)
			<-h.resume
		}
		return err
	}
}

func (h muteLookupBarrier) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestCheckMuteUsesExistingBotNamespace(t *testing.T) {
	server := setupMuteRedis(t)
	server.Set(RedisKey("oc_muted"), "1")
	cfg := config.Get()
	cfg.LarkConfig = &config.LarkConfig{AppID: "cli_other", BotOpenID: "ou_other"}
	if err := Check(context.Background(), "oc_muted"); err != nil {
		t.Fatalf("other bot inherited mute: %v", err)
	}
}

func TestCheckMuteLazilyInitializesConfiguredRedis(t *testing.T) {
	server := setupMuteRedis(t)
	server.Set(RedisKey("oc_muted"), "1")
	redisdal.RedisClient = nil
	if err := Check(context.Background(), "oc_muted"); !errors.Is(err, ErrMuted) {
		t.Fatalf("uninitialized configured Redis bypassed mute: %v", err)
	}
}

func TestCheckMuteAllowsUnconfiguredRedisButKeepsSuppression(t *testing.T) {
	setupMuteRedis(t)
	redisdal.RedisClient = nil
	config.Get().RedisConfig = nil
	if err := Check(context.Background(), "oc_chat"); err != nil {
		t.Fatalf("unconfigured Redis prevented ordinary output: %v", err)
	}
	ctx := WithTrigger(context.Background(), Trigger{ChatID: "oc_chat", Mentioned: true})
	SuppressCurrent(ctx)
	if err := Check(ctx, "oc_chat"); !errors.Is(err, ErrMuted) {
		t.Fatalf("unconfigured Redis discarded per-turn suppression: %v", err)
	}
}

func TestCheckMuteResolvesEmptyTargetOnlyFromTrustedTrigger(t *testing.T) {
	server := setupMuteRedis(t)
	server.Set(RedisKey("oc_muted"), "1")
	ctx := WithTrigger(context.Background(), Trigger{ChatID: "oc_muted"})
	if err := Check(ctx, ""); !errors.Is(err, ErrMuted) {
		t.Fatalf("empty target failed to enforce trusted trigger chat: %v", err)
	}
	if err := Check(context.Background(), ""); err == nil {
		t.Fatal("unknown target allowed configured output")
	}
}

func setupMuteRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousClient := redisdal.RedisClient
	redisdal.RedisClient = client
	cfg := config.Get()
	previousLark, previousRedis := cfg.LarkConfig, cfg.RedisConfig
	cfg.LarkConfig = &config.LarkConfig{AppID: "cli_mute", BotOpenID: "ou_mute"}
	cfg.RedisConfig = &config.RedisConfig{Addr: server.Addr()}
	t.Cleanup(func() {
		if current := redisdal.RedisClient; current != nil && current != client {
			_ = current.Close()
		}
		redisdal.RedisClient = previousClient
		cfg.LarkConfig, cfg.RedisConfig = previousLark, previousRedis
		_ = client.Close()
	})
	return server
}
