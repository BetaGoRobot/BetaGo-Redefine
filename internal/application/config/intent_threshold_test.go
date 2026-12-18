package config

import (
	"context"
	"strconv"
	"testing"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/botidentity"
	infraConfig "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	"github.com/pelletier/go-toml/v2"
)

func TestIntentReplyThresholdTomlFallback(t *testing.T) {
	oldConfig, oldIdentity := currentBaseConfig, currentBotIdentity
	currentBotIdentity = func() botidentity.Identity { return botidentity.Identity{} }
	t.Cleanup(func() { currentBaseConfig, currentBotIdentity = oldConfig, oldIdentity })

	for _, tc := range []struct {
		name     string
		toml     string
		noConfig bool
		want     int
	}{
		{name: "missing_base_config", noConfig: true, want: 90},
		{name: "missing_rate_config", want: 90},
		{name: "missing_threshold", toml: "[rate_config]\nrepeat_default_rate = 10\n", want: 90},
		{name: "zero_threshold", toml: "[rate_config]\nintent_reply_threshold = 0\n", want: 90},
		{name: "negative_threshold", toml: "[rate_config]\nintent_reply_threshold = -1\n", want: 90},
		{name: "lower_positive_threshold", toml: "[rate_config]\nintent_reply_threshold = 60\n", want: 60},
		{name: "production_positive_threshold", toml: "[rate_config]\nintent_reply_threshold = 85\n", want: 85},
		{name: "higher_positive_threshold", toml: "[rate_config]\nintent_reply_threshold = 95\n", want: 95},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg *infraConfig.BaseConfig
			if !tc.noConfig {
				cfg = &infraConfig.BaseConfig{}
				if err := toml.Unmarshal([]byte(tc.toml), cfg); err != nil {
					t.Fatal(err)
				}
			}
			currentBaseConfig = func() *infraConfig.BaseConfig { return cfg }

			got := NewManager().GetInt(context.Background(), KeyIntentReplyThreshold, "", "")
			if got != tc.want {
				t.Fatalf("intent reply threshold = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestIntentReplyThresholdPreservesScopedOverrides(t *testing.T) {
	oldConfig, oldIdentity := currentBaseConfig, currentBotIdentity
	currentBaseConfig = func() *infraConfig.BaseConfig {
		return &infraConfig.BaseConfig{RateConfig: &infraConfig.RateConfig{IntentReplyThreshold: 85}}
	}
	currentBotIdentity = func() botidentity.Identity { return botidentity.Identity{} }
	t.Cleanup(func() { currentBaseConfig, currentBotIdentity = oldConfig, oldIdentity })

	manager := NewManager()
	for _, tc := range []struct {
		name   string
		scope  ConfigScope
		chatID string
		openID string
		value  int
	}{
		{name: "global", scope: ScopeGlobal, value: 82},
		{name: "chat", scope: ScopeChat, chatID: "oc_chat", value: 87},
		{name: "user", scope: ScopeUser, openID: "ou_actor", value: 80},
		{name: "chat_user", scope: ScopeUser, chatID: "oc_chat", openID: "ou_actor", value: 75},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager.cache[buildConfigKey(tc.scope, tc.chatID, tc.openID, KeyIntentReplyThreshold)] = strconv.Itoa(tc.value)
			if got := manager.GetInt(context.Background(), KeyIntentReplyThreshold, "oc_chat", "ou_actor"); got != tc.value {
				t.Fatalf("intent reply threshold = %d, want scoped override %d", got, tc.value)
			}
		})
	}
}
