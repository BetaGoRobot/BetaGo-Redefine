package lark

import (
	"context"
	"errors"
	"testing"
	"time"

	appcardaction "github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/cardaction"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/mutestate"
	appconfig "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	redisdal "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/redis"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
	"github.com/alicebob/miniredis/v2"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/redis/go-redis/v9"
)

func TestCardActionHandlerMuteResponseBoundary(t *testing.T) {
	for _, tc := range []struct {
		name          string
		initialMuted  bool
		muteDuring    bool
		unmuteDuring  bool
		lookupFailure bool
		staleMention  bool
		wantCard      bool
	}{
		{name: "unmuted", wantCard: true},
		{name: "muted", initialMuted: true},
		{name: "mute_during_dispatch", muteDuring: true},
		{name: "explicit_unmute_during_dispatch", initialMuted: true, unmuteDuring: true, wantCard: true},
		{name: "lookup_failure", lookupFailure: true},
		{name: "stale_mention_context", initialMuted: true, staleMention: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, recorded := installCardMuteTest(t)
			key := mutestate.RedisKey("oc_card_chat")
			if tc.initialMuted {
				server.Set(key, "1")
			}
			actionName := "test.mute." + t.Name()
			appcardaction.RegisterSync(actionName, func(context.Context, *appcardaction.Context) (*callback.CardActionTriggerResponse, error) {
				if tc.muteDuring {
					server.Set(key, "1")
				}
				if tc.unmuteDuring {
					server.Del(key)
				}
				if tc.lookupFailure {
					server.SetError("ERR mute lookup unavailable")
				}
				response := appcardaction.RawCardPayloadOnly(map[string]any{"schema": "2.0"})
				response.Toast = appcardaction.InfoToast("safe callback feedback").Toast
				return response, nil
			})

			sink := &handlerFeedbackSinkFake{}
			handlerSet := NewHandlerSet(HandlerSetOptions{ReactionExecutor: immediateSubmitter{}, FeedbackSink: sink})
			ctx := context.Background()
			if tc.staleMention {
				ctx = mutestate.WithTrigger(ctx, mutestate.Trigger{ChatID: "oc_card_chat", MessageID: "old-mentioned-message", Mentioned: true})
			}
			event := newCardActionEvent("om_callback", actionName)
			response, err := handlerSet.CardActionHandler(ctx, event)
			if err != nil {
				t.Fatal(err)
			}
			if response == nil {
				t.Fatal("expected callback response with safe toast")
			}
			if gotCard := response.Card != nil; gotCard != tc.wantCard {
				t.Errorf("callback returned card = %v, want %v", gotCard, tc.wantCard)
			}
			if response.Toast == nil || response.Toast.Content != "safe callback feedback" {
				t.Errorf("safe toast was not retained: %#v", response.Toast)
			}
			if len(sink.cards) != 1 || sink.cards[0].TargetMessageID != "om_callback" {
				t.Errorf("card feedback was not retained: %#v", sink.cards)
			}
			select {
			case got := <-recorded:
				if got != event {
					t.Error("recorded a different callback event")
				}
			case <-time.After(time.Second):
				t.Fatal("callback operation was not recorded")
			}
			if wantMuted := (tc.initialMuted || tc.muteDuring) && !tc.unmuteDuring; server.Exists(key) != wantMuted {
				t.Error("callback boundary changed persistent mute state")
			}
		})
	}
}

func TestCardActionHandlerBindsUnmentionedCallbackTrigger(t *testing.T) {
	server, _ := installCardMuteTest(t)
	server.Set(mutestate.RedisKey("oc_card_chat"), "1")
	parentCtx := mutestate.WithTrigger(context.Background(), mutestate.Trigger{
		ChatID: "oc_card_chat", MessageID: "old-mentioned-message", Mentioned: true,
	})
	var (
		gotTrigger mutestate.Trigger
		bound      bool
		checkErr   error
	)
	actionName := "test.mute." + t.Name()
	appcardaction.RegisterSync(actionName, func(ctx context.Context, _ *appcardaction.Context) (*callback.CardActionTriggerResponse, error) {
		gotTrigger, bound = mutestate.TriggerFromContext(ctx)
		checkErr = mutestate.Check(ctx, "oc_card_chat")
		return appcardaction.InfoToast("ok"), nil
	})
	if _, err := NewHandlerSet(HandlerSetOptions{}).CardActionHandler(parentCtx, newCardActionEvent("om_callback", actionName)); err != nil {
		t.Fatal(err)
	}
	if want := (mutestate.Trigger{ChatID: "oc_card_chat", MessageID: "om_callback", Mentioned: false}); !bound || gotTrigger != want {
		t.Fatalf("callback trigger = %#v, bound = %v, want %#v", gotTrigger, bound, want)
	}
	if !errors.Is(checkErr, mutestate.ErrMuted) {
		t.Fatalf("callback tool mute check = %v, want ErrMuted", checkErr)
	}
	if parentTrigger, _ := mutestate.TriggerFromContext(parentCtx); !parentTrigger.Mentioned {
		t.Fatal("callback changed parent ingress context")
	}
}

func TestCardActionHandlerMutePreservesNilAndErrorResponses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response *callback.CardActionTriggerResponse
		err      error
	}{
		{name: "nil_response"},
		{name: "dispatch_error", err: errors.New("test callback failure")},
		{name: "card_and_error", response: appcardaction.RawCardPayloadOnly(map[string]any{"schema": "2.0"}), err: errors.New("test callback failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := installCardMuteTest(t)
			server.Set(mutestate.RedisKey("oc_card_chat"), "1")
			actionName := "test.mute." + t.Name()
			appcardaction.RegisterSync(actionName, func(context.Context, *appcardaction.Context) (*callback.CardActionTriggerResponse, error) {
				return tc.response, tc.err
			})
			response, err := NewHandlerSet(HandlerSetOptions{}).CardActionHandler(context.Background(), newCardActionEvent("om_callback", actionName))
			if err != nil {
				t.Fatal(err)
			}
			if tc.err == nil {
				if response != nil {
					t.Fatalf("nil callback response changed: %#v", response)
				}
			} else if response == nil || response.Card != nil || response.Toast == nil || response.Toast.Type != "error" {
				t.Fatalf("expected error toast without card: %#v", response)
			}
		})
	}
}

func TestCardActionHandlerMuteRejectsInvalidCallbackSafely(t *testing.T) {
	for _, name := range []string{"nil_callback", "nil_event", "nil_context", "nil_operator", "nil_action"} {
		t.Run(name, func(t *testing.T) {
			server, _ := installCardMuteTest(t)
			server.Set(mutestate.RedisKey("oc_card_chat"), "1")
			ctx := mutestate.WithTrigger(context.Background(), mutestate.Trigger{ChatID: "oc_card_chat", MessageID: "om_callback"})
			event := newCardActionEvent("om_callback", "test.invalid.callback")
			switch name {
			case "nil_callback":
				event = nil
			case "nil_event":
				event.Event = nil
			case "nil_context":
				event.Event.Context = nil
			case "nil_operator":
				event.Event.Operator = nil
			case "nil_action":
				event.Event.Action = nil
			}
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Errorf("invalid callback panicked: %v", recovered)
				}
			}()
			response, err := NewHandlerSet(HandlerSetOptions{}).CardActionHandler(ctx, event)
			if err != nil {
				t.Fatal(err)
			}
			if response == nil || response.Card != nil || response.Toast == nil || response.Toast.Type != "error" {
				t.Fatalf("expected invalid callback error toast without card: %#v", response)
			}
		})
	}
}

func installCardMuteTest(t *testing.T) (*miniredis.Miniredis, <-chan *callback.CardActionTriggerEvent) {
	t.Helper()
	installHandlerTestConfig(t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	previousClient := redisdal.RedisClient
	redisdal.RedisClient = client
	cfg := appconfig.Get()
	previousRedis, previousLark := cfg.RedisConfig, cfg.LarkConfig
	cfg.RedisConfig = &appconfig.RedisConfig{Addr: server.Addr()}
	cfg.LarkConfig = &appconfig.LarkConfig{AppID: "cli_callback_mute", BotOpenID: "ou_callback_mute"}
	previousMetaBuilder, previousRecorder := buildCardActionMetaData, recordCardAction
	buildCardActionMetaData = func(_ context.Context, chatID, openID string) *xhandler.BaseMetaData {
		return &xhandler.BaseMetaData{ChatID: chatID, OpenID: openID}
	}
	recorded := make(chan *callback.CardActionTriggerEvent, 1)
	recordCardAction = func(_ context.Context, event *callback.CardActionTriggerEvent) { recorded <- event }
	t.Cleanup(func() {
		buildCardActionMetaData, recordCardAction = previousMetaBuilder, previousRecorder
		redisdal.RedisClient = previousClient
		cfg.RedisConfig, cfg.LarkConfig = previousRedis, previousLark
		_ = client.Close()
	})
	return server, recorded
}
