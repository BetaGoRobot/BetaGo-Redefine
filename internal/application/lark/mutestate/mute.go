package mutestate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/botidentity"
	redisdal "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/redis"
)

const RedisKeyPrefix = "betago:mute"

var ErrMuted = errors.New("bot is muted in this chat")

// Trigger is trusted ingress information, never model-provided tool arguments.
type Trigger struct {
	ChatID, MessageID string
	Mentioned         bool
}

type triggerKey struct{}

type turnState struct {
	trigger    Trigger
	suppressed atomic.Bool
}

// WithTrigger starts a turn whose suppression state is shared by derived contexts.
func WithTrigger(ctx context.Context, trigger Trigger) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	trigger.ChatID = strings.TrimSpace(trigger.ChatID)
	trigger.MessageID = strings.TrimSpace(trigger.MessageID)
	return context.WithValue(ctx, triggerKey{}, &turnState{trigger: trigger})
}

func TriggerFromContext(ctx context.Context) (Trigger, bool) {
	if state := stateFromContext(ctx); state != nil {
		return state.trigger, true
	}
	return Trigger{}, false
}

// SuppressCurrent prevents further output from a turn that successfully set mute.
func SuppressCurrent(ctx context.Context) {
	if state := stateFromContext(ctx); state != nil {
		state.suppressed.Store(true)
	}
}

// Check reads current mute state at each boundary. A mention permits only its
// own chat and cannot override successful mute within the same turn.
func Check(ctx context.Context, chatID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	chatID = strings.TrimSpace(chatID)
	state := stateFromContext(ctx)
	if state != nil {
		if chatID == "" {
			chatID = state.trigger.ChatID
		}
		if chatID != "" && chatID == state.trigger.ChatID && state.suppressed.Load() {
			return ErrMuted
		}
	}
	if redisdal.RedisClient == nil && !redisdal.HasConfig() {
		return nil
	}
	if chatID == "" {
		return errors.New("chat_id is required to check mute state")
	}
	client := redisdal.GetRedisClient()
	if client == nil {
		return errors.New("Redis client unavailable for mute state")
	}
	muted, err := client.Exists(ctx, RedisKey(chatID)).Result()
	if err != nil {
		return fmt.Errorf("check mute state: %w", err)
	}
	if state != nil && state.trigger.ChatID == chatID && state.suppressed.Load() {
		return ErrMuted
	}
	if muted == 0 || (state != nil && state.trigger.ChatID == chatID && state.trigger.Mentioned) {
		return nil
	}
	return ErrMuted
}

func stateFromContext(ctx context.Context) *turnState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(triggerKey{}).(*turnState)
	return state
}

func RedisKey(chatID string) string {
	return botidentity.Current().NamespaceKey(RedisKeyPrefix, chatID)
}
