package config

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/botidentity"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	infraDB "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db/model"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db/query"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/otel"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/logs"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
	"go.opentelemetry.io/otel/attribute"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ConfigKey 配置键类型
type ConfigKey string

const (
	// 概率配置
	KeyReactionDefaultRate       ConfigKey = "reaction_default_rate"
	KeyReactionFollowDefaultRate ConfigKey = "reaction_follow_default_rate"
	KeyRepeatDefaultRate         ConfigKey = "repeat_default_rate"
	KeyImitateDefaultRate        ConfigKey = "imitate_default_rate"
	KeyIntentFallbackRate        ConfigKey = "intent_fallback_rate"
	KeyIntentReplyThreshold      ConfigKey = "intent_reply_threshold"

	// 开关配置
	KeyIntentRecognitionEnabled                ConfigKey = "intent_recognition_enabled"
	KeyChunkEnabled                            ConfigKey = "chunk_enabled"
	KeyConversationRuntimeEnabled              ConfigKey = "conversation_runtime_enabled"
	KeyConversationCallbackContinuationEnabled ConfigKey = "conversation_callback_continuation_enabled"
	KeyConversationParallelEvaluationEnabled   ConfigKey = "conversation_parallel_evaluation_enabled"
	KeyAgentCardEnabled                        ConfigKey = "agent_card_enabled"

	// 字符串配置
	KeyChatMode            ConfigKey = "chat_mode"
	KeyChatReasoningModel  ConfigKey = "chat_reasoning_model"
	KeyChatNormalModel     ConfigKey = "chat_normal_model"
	KeyIntentLiteModel     ConfigKey = "intent_lite_model"
	KeyArkModelOptions     ConfigKey = "ark_model_options"
	KeyLarkCardActionIndex ConfigKey = "lark_card_action_index"
	KeyLarkMsgIndex        ConfigKey = "lark_msg_index"
	KeyLarkChunkIndex      ConfigKey = "lark_chunk_index"

	// 业务开关
	KeyMusicCardInThread ConfigKey = "music_card_in_thread"
	KeyWithDrawReplace   ConfigKey = "with_draw_replace"
	KeyTwoPhaseChat      ConfigKey = "two_phase_chat"

	// 历史挡板与纠错配置
	KeyHistoryCutoffTime ConfigKey = "history_cutoff_time"
	KeyChatCorrections   ConfigKey = "chat_corrections"
	KeyChatExtraContext  ConfigKey = "chat_extra_context"
	KeyChatPersona       ConfigKey = "chat_persona"
)

// ConfigScope 配置作用域
type ConfigScope string

const (
	ScopeGlobal ConfigScope = "global"
	ScopeChat   ConfigScope = "chat"
	ScopeUser   ConfigScope = "user"
)

// Feature 功能定义
type Feature struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	Category       string `json:"category"`
	DefaultEnabled bool   `json:"default_enabled"` // 默认是否启用
}

var (
	currentBotIdentity = botidentity.Current
	currentBaseConfig  = config.Get
)

// IsValidFeature 检查功能名称是否有效（始终返回 true，兼容旧代码）
func IsValidFeature(name string) bool {
	return true
}

// buildConfigKey 构建带作用域的配置键
// 格式: bot:app_id:bot_open_id:scope:chat_id:user_id:key
func buildConfigKey(scope ConfigScope, chatID, openID string, key ConfigKey) string {
	return namespaceConfigKey(buildRawConfigKey(scope, chatID, openID, key))
}

func buildRawConfigKey(scope ConfigScope, chatID, openID string, key ConfigKey) string {
	parts := []string{string(scope)}
	if chatID != "" {
		parts = append(parts, chatID)
	}
	if openID != "" {
		parts = append(parts, openID)
	}
	parts = append(parts, string(key))
	return strings.Join(parts, ":")
}

// buildFeatureBlockKey 构建功能屏蔽的配置键
func buildFeatureBlockKey(scope ConfigScope, chatID, openID, feature string) string {
	return namespaceConfigKey(buildRawFeatureBlockKey(scope, chatID, openID, feature))
}

func buildRawFeatureBlockKey(scope ConfigScope, chatID, openID, feature string) string {
	parts := []string{"feature_block", string(scope)}
	if chatID != "" {
		parts = append(parts, chatID)
	}
	if openID != "" {
		parts = append(parts, openID)
	}
	parts = append(parts, feature)
	return strings.Join(parts, ":")
}

func namespaceConfigKey(rawKey string) string {
	if rawKey == "" {
		return ""
	}
	namespace := currentBotNamespacePrefix()
	if namespace == "" {
		return rawKey
	}
	return namespace + ":" + rawKey
}

func currentBotNamespacePrefix() string {
	identity := currentBotIdentity()
	if !identity.Valid() {
		return ""
	}
	return strings.Join([]string{
		"bot",
		strings.TrimSpace(identity.AppID),
		strings.TrimSpace(identity.BotOpenID),
	}, ":")
}

func buildConfigListPrefix(scope ConfigScope, chatID, openID string) string {
	rawPrefix := buildRawConfigListPrefix(scope, chatID, openID)
	namespace := currentBotNamespacePrefix()
	switch {
	case namespace == "":
		return rawPrefix
	case rawPrefix == "":
		return namespace + ":"
	default:
		return namespace + ":" + rawPrefix
	}
}

func buildRawConfigListPrefix(scope ConfigScope, chatID, openID string) string {
	switch scope {
	case ScopeGlobal:
		return "global:"
	case ScopeChat:
		if chatID != "" {
			return fmt.Sprintf("chat:%s:", chatID)
		}
		return "chat:"
	case ScopeUser:
		if chatID != "" && openID != "" {
			return fmt.Sprintf("user:%s:%s:", chatID, openID)
		}
		if openID != "" {
			return fmt.Sprintf("user::%s:", openID)
		}
		return "user:"
	default:
		return ""
	}
}

func stripBotNamespace(fullKey string) string {
	parts := strings.SplitN(fullKey, ":", 4)
	if len(parts) == 4 && parts[0] == "bot" {
		return parts[3]
	}
	return fullKey
}

// Manager 配置管理器
type Manager struct {
	cache           map[string]string
	mu              sync.RWMutex
	writeMu         sync.Mutex
	mutationStore   configMutationStore
	getFeaturesFunc func() []Feature // 获取功能列表的回调
}

// ConfigMutation describes one atomic dynamic-config change. A nil Value
// deletes the scoped value so callers inherit the next configuration layer.
type ConfigMutation struct {
	Key    ConfigKey
	Scope  ConfigScope
	ChatID string
	OpenID string
	Value  *string
}

type persistedConfigMutation struct {
	FullKey string
	Value   *string
}

type configMutationStore interface {
	Apply(context.Context, []persistedConfigMutation) error
}

type gormConfigMutationStore struct{}

func (gormConfigMutationStore) Apply(
	ctx context.Context,
	mutations []persistedConfigMutation,
) error {
	upserts := make([]*model.DynamicConfig, 0, len(mutations))
	deletes := make([]string, 0, len(mutations))
	for _, mutation := range mutations {
		if mutation.Value == nil {
			deletes = append(deletes, mutation.FullKey)
			continue
		}
		upserts = append(upserts, &model.DynamicConfig{
			Key:   mutation.FullKey,
			Value: *mutation.Value,
		})
	}
	base := query.DynamicConfig.WithContext(ctx).UnderlyingDB()
	return base.Transaction(func(tx *gorm.DB) error {
		db := tx.WithContext(ctx)
		if len(upserts) > 0 {
			if err := db.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "key"}},
				DoUpdates: clause.AssignmentColumns([]string{"value"}),
			}).Create(&upserts).Error; err != nil {
				return err
			}
		}
		if len(deletes) > 0 {
			if err := db.Where("key IN ?", deletes).
				Delete(&model.DynamicConfig{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

type ConfigReadOptions struct {
	BypassCache bool
}

// NewManager 创建新的配置管理器
func NewManager() *Manager {
	return newManagerWithMutationStore(gormConfigMutationStore{})
}

func newManagerWithMutationStore(store configMutationStore) *Manager {
	return &Manager{
		cache:         make(map[string]string),
		mutationStore: store,
	}
}

// SetGetFeaturesFunc 设置获取功能列表的回调
func (m *Manager) SetGetFeaturesFunc(fn func() []Feature) {
	m.getFeaturesFunc = fn
}

// ==========================================
// 配置读取方法（支持多级优先级）
// ==========================================

// GetInt 获取整数配置
// 优先级: chat:user > user > chat > global > toml > default
func (m *Manager) GetInt(ctx context.Context, key ConfigKey, chatID, openID string) (result int) {
	source := "toml"
	defer func() {
		RecordResolvedConfigValue(ctx, key, strconv.Itoa(result), source)
	}()
	// 1. 尝试 chat:user 级别
	if chatID != "" && openID != "" {
		if val, ok := m.getConfig(ctx, ScopeUser, chatID, openID, key); ok {
			if intVal, err := strconv.Atoi(val); err == nil {
				result = intVal
				source = "chat_user"
				return result
			}
		}
	}

	// 2. 尝试 user 级别
	if openID != "" {
		if val, ok := m.getConfig(ctx, ScopeUser, "", openID, key); ok {
			if intVal, err := strconv.Atoi(val); err == nil {
				result = intVal
				source = "user"
				return result
			}
		}
	}

	// 3. 尝试 chat 级别
	if chatID != "" {
		if val, ok := m.getConfig(ctx, ScopeChat, chatID, "", key); ok {
			if intVal, err := strconv.Atoi(val); err == nil {
				result = intVal
				source = "chat"
				return result
			}
		}
	}

	// 4. 尝试 global 级别
	if val, ok := m.getConfig(ctx, ScopeGlobal, "", "", key); ok {
		if intVal, err := strconv.Atoi(val); err == nil {
			result = intVal
			source = "global"
			return result
		}
	}

	// 5. 回退到 TOML 配置
	result = m.getIntFromToml(key)
	return result
}

// GetBool 获取布尔配置
func (m *Manager) GetBool(ctx context.Context, key ConfigKey, chatID, openID string) (result bool) {
	source := "toml"
	defer func() {
		RecordResolvedConfigValue(ctx, key, strconv.FormatBool(result), source)
	}()
	// 1. 尝试 chat:user 级别
	if chatID != "" && openID != "" {
		if val, ok := m.getConfig(ctx, ScopeUser, chatID, openID, key); ok {
			if boolVal, err := strconv.ParseBool(val); err == nil {
				result = boolVal
				source = "chat_user"
				return result
			}
		}
	}

	// 2. 尝试 user 级别
	if openID != "" {
		if val, ok := m.getConfig(ctx, ScopeUser, "", openID, key); ok {
			if boolVal, err := strconv.ParseBool(val); err == nil {
				result = boolVal
				source = "user"
				return result
			}
		}
	}

	// 3. 尝试 chat 级别
	if chatID != "" {
		if val, ok := m.getConfig(ctx, ScopeChat, chatID, "", key); ok {
			if boolVal, err := strconv.ParseBool(val); err == nil {
				result = boolVal
				source = "chat"
				return result
			}
		}
	}

	// 4. 尝试 global 级别
	if val, ok := m.getConfig(ctx, ScopeGlobal, "", "", key); ok {
		if boolVal, err := strconv.ParseBool(val); err == nil {
			result = boolVal
			source = "global"
			return result
		}
	}

	// 5. 回退到 TOML 配置
	result = m.getBoolFromToml(key)
	return result
}

// GetBoolOverride resolves only persisted runtime overrides. The boolean return
// distinguishes an explicit false from an absent override, allowing TOML
// rollout policies to remain the fallback while preserving an emergency
// per-chat/global kill switch.
func (m *Manager) GetBoolOverride(
	ctx context.Context,
	key ConfigKey,
	chatID string,
	openID string,
) (bool, bool) {
	for _, candidate := range []struct {
		scope  ConfigScope
		chatID string
		openID string
	}{
		{ScopeUser, chatID, openID},
		{ScopeUser, "", openID},
		{ScopeChat, chatID, ""},
		{ScopeGlobal, "", ""},
	} {
		if candidate.scope == ScopeUser && candidate.openID == "" {
			continue
		}
		if candidate.scope == ScopeChat && candidate.chatID == "" {
			continue
		}
		value, ok := m.getConfig(
			ctx,
			candidate.scope,
			candidate.chatID,
			candidate.openID,
			key,
		)
		if !ok {
			continue
		}
		parsed, err := strconv.ParseBool(value)
		if err == nil {
			return parsed, true
		}
	}
	return false, false
}

// GetScopedBoolOverride reads exactly one persisted scope. It intentionally
// does not fall through to broader scopes or TOML, so callers can distinguish
// inherit from an explicit false value.
func (m *Manager) GetScopedBoolOverride(
	ctx context.Context,
	key ConfigKey,
	scope ConfigScope,
	chatID string,
	openID string,
) (bool, bool) {
	raw, ok := m.getConfig(ctx, scope, chatID, openID, key)
	if !ok {
		return false, false
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false
	}
	return value, true
}

// GetString 获取字符串配置
func (m *Manager) GetString(ctx context.Context, key ConfigKey, chatID, openID string) (result string) {
	source := "toml"
	defer func() {
		RecordResolvedConfigValue(ctx, key, result, source)
	}()
	// 1. 尝试 chat_user 级别（当同时有 chatID 和 openID 时）
	if chatID != "" && openID != "" {
		if val, ok := m.getConfig(ctx, ScopeUser, chatID, openID, key); ok {
			result = val
			source = "chat_user"
			return result
		}
	}

	// 2. 尝试 user 级别
	if openID != "" {
		if val, ok := m.getConfig(ctx, ScopeUser, "", openID, key); ok {
			result = val
			source = "user"
			return result
		}
	}

	// 3. 尝试 chat 级别
	if chatID != "" {
		if val, ok := m.getConfig(ctx, ScopeChat, chatID, "", key); ok {
			result = val
			source = "chat"
			return result
		}
	}

	// 4. 尝试 global 级别
	if val, ok := m.getConfig(ctx, ScopeGlobal, "", "", key); ok {
		result = val
		source = "global"
		return result
	}

	// 5. 回退到 TOML 配置
	result = m.getStringFromToml(key)
	return result
}

// getConfig 从数据库获取配置
func (m *Manager) getConfig(ctx context.Context, scope ConfigScope, chatID, openID string, key ConfigKey) (string, bool) {
	return m.getConfigWithOptions(ctx, scope, chatID, openID, key, ConfigReadOptions{})
}

func (m *Manager) getConfigWithOptions(ctx context.Context, scope ConfigScope, chatID, openID string, key ConfigKey, options ConfigReadOptions) (string, bool) {
	fullKey := buildConfigKey(scope, chatID, openID, key)
	return m.getConfigByFullKeyWithOptions(ctx, fullKey, options)
}

// getConfigByFullKey 通过完整键获取配置
func (m *Manager) getConfigByFullKey(ctx context.Context, fullKey string) (string, bool) {
	return m.getConfigByFullKeyWithOptions(ctx, fullKey, ConfigReadOptions{})
}

func (m *Manager) getConfigByFullKeyWithOptions(ctx context.Context, fullKey string, options ConfigReadOptions) (string, bool) {
	if !options.BypassCache {
		if val, ok, hit := lookupConfigValueFromTraceCache(ctx, fullKey); hit {
			return val, ok
		}
		m.mu.RLock()
		if val, ok := m.cache[fullKey]; ok {
			m.mu.RUnlock()
			storeConfigValueInTraceCache(ctx, fullKey, val, true)
			return val, true
		}
		m.mu.RUnlock()
	}
	if infraDB.DB() == nil {
		storeConfigValueInTraceCache(ctx, fullKey, "", false)
		return "", false
	}

	ins := query.Q.DynamicConfig
	if options.BypassCache {
		if noCacheQuery := infraDB.QueryWithoutCache(); noCacheQuery != nil {
			ins = noCacheQuery.DynamicConfig
		}
	}

	cfgs, err := ins.WithContext(ctx).
		Where(ins.Key.Eq(fullKey)).
		Find()

	if err == nil && len(cfgs) > 0 {
		cfg := cfgs[0]
		m.mu.Lock()
		m.cache[fullKey] = cfg.Value
		m.mu.Unlock()
		storeConfigValueInTraceCache(ctx, fullKey, cfg.Value, true)
		return cfg.Value, true
	}
	storeConfigValueInTraceCache(ctx, fullKey, "", false)

	return "", false
}

// getIntFromToml 从 TOML 配置获取整数
func (m *Manager) getIntFromToml(key ConfigKey) int {
	cfg := currentBaseConfig()
	if cfg == nil {
		return m.getDefaultInt(key)
	}

	switch key {
	case KeyReactionDefaultRate:
		if cfg.RateConfig == nil {
			return m.getDefaultInt(key)
		}
		return cfg.RateConfig.ReactionDefaultRate
	case KeyReactionFollowDefaultRate:
		if cfg.RateConfig == nil {
			return m.getDefaultInt(key)
		}
		return cfg.RateConfig.ReactionFollowDefaultRate
	case KeyRepeatDefaultRate:
		if cfg.RateConfig == nil {
			return m.getDefaultInt(key)
		}
		return cfg.RateConfig.RepeatDefaultRate
	case KeyImitateDefaultRate:
		if cfg.RateConfig == nil {
			return m.getDefaultInt(key)
		}
		return cfg.RateConfig.ImitateDefaultRate
	case KeyIntentFallbackRate:
		if cfg.RateConfig == nil {
			return m.getDefaultInt(key)
		}
		return cfg.RateConfig.IntentFallbackRate
	case KeyIntentReplyThreshold:
		if cfg.RateConfig == nil || cfg.RateConfig.IntentReplyThreshold <= 0 {
			return m.getDefaultInt(key)
		}
		return cfg.RateConfig.IntentReplyThreshold
	default:
		return m.getDefaultInt(key)
	}
}

// getBoolFromToml 从 TOML 配置获取布尔值
func (m *Manager) getBoolFromToml(key ConfigKey) bool {
	cfg := currentBaseConfig()
	if cfg == nil {
		return m.getDefaultBool(key)
	}

	switch key {
	case KeyIntentRecognitionEnabled:
		if cfg.RateConfig == nil {
			return m.getDefaultBool(key)
		}
		return cfg.RateConfig.IntentRecognitionEnabled
	case KeyMusicCardInThread:
		if cfg.NeteaseMusicConfig == nil {
			return m.getDefaultBool(key)
		}
		return cfg.NeteaseMusicConfig.MusicCardInThread
	case KeyWithDrawReplace:
		if cfg.LarkConfig == nil {
			return m.getDefaultBool(key)
		}
		return cfg.LarkConfig.WithDrawReplace
	case KeyTwoPhaseChat:
		if cfg.RateConfig == nil {
			return m.getDefaultBool(key)
		}
		return cfg.RateConfig.TwoPhaseChat
	default:
		return m.getDefaultBool(key)
	}
}

func (m *Manager) getStringFromToml(key ConfigKey) string {
	cfg := currentBaseConfig()
	if cfg == nil {
		return m.getDefaultString(key)
	}

	switch key {
	case KeyArkModelOptions:
		if cfg.ArkConfig == nil || cfg.ArkConfig.ModelOptions == nil {
			return "{}"
		}
		value, _ := json.Marshal(cfg.ArkConfig.ModelOptions)
		return string(value)
	case KeyChatMode:
		return m.getDefaultString(key)
	case KeyChatReasoningModel:
		if cfg.ArkConfig == nil {
			return m.getDefaultString(key)
		}
		return cfg.ArkConfig.ReasoningModel
	case KeyChatNormalModel:
		if cfg.ArkConfig == nil {
			return m.getDefaultString(key)
		}
		return cfg.ArkConfig.NormalModel
	case KeyIntentLiteModel:
		if cfg.ArkConfig == nil {
			return m.getDefaultString(key)
		}
		return cfg.ArkConfig.LiteModel
	case KeyLarkCardActionIndex:
		if cfg.OpensearchConfig == nil {
			return m.getDefaultString(key)
		}
		return cfg.OpensearchConfig.LarkCardActionIndex
	case KeyLarkMsgIndex:
		if cfg.OpensearchConfig == nil {
			return m.getDefaultString(key)
		}
		return cfg.OpensearchConfig.LarkMsgIndex
	case KeyLarkChunkIndex:
		if cfg.OpensearchConfig == nil {
			return m.getDefaultString(key)
		}
		return cfg.OpensearchConfig.LarkChunkIndex
	default:
		return m.getDefaultString(key)
	}
}

// getDefaultInt 获取默认整数值
func (m *Manager) getDefaultInt(key ConfigKey) int {
	switch key {
	case KeyReactionDefaultRate:
		return 30
	case KeyReactionFollowDefaultRate:
		return 10
	case KeyRepeatDefaultRate:
		return 10
	case KeyImitateDefaultRate:
		return 50
	case KeyIntentFallbackRate:
		return 10
	case KeyIntentReplyThreshold:
		return 90
	default:
		return 0
	}
}

// getDefaultBool 获取默认布尔值
func (m *Manager) getDefaultBool(key ConfigKey) bool {
	switch key {
	case KeyIntentRecognitionEnabled:
		return true
	case KeyChunkEnabled:
		return true
	default:
		return false
	}
}

func (m *Manager) getDefaultString(key ConfigKey) string {
	switch key {
	case KeyArkModelOptions:
		return "{}"
	case KeyChatMode:
		return string(ChatModeStandard)
	default:
		return ""
	}
}

// ==========================================
// 配置设置方法
// ==========================================

// SetInt 设置整数配置
func (m *Manager) SetInt(ctx context.Context, key ConfigKey, scope ConfigScope, chatID, openID string, value int) error {
	return m.SetString(ctx, key, scope, chatID, openID, strconv.Itoa(value))
}

// SetBool 设置布尔配置
func (m *Manager) SetBool(ctx context.Context, key ConfigKey, scope ConfigScope, chatID, openID string, value bool) error {
	return m.SetString(ctx, key, scope, chatID, openID, strconv.FormatBool(value))
}

// SetString 设置字符串配置
func (m *Manager) SetString(ctx context.Context, key ConfigKey, scope ConfigScope, chatID, openID string, value string) error {
	return m.ApplyConfigMutations(ctx, []ConfigMutation{{
		Key: key, Scope: scope, ChatID: chatID, OpenID: openID, Value: &value,
	}}, nil)
}

// setConfigByFullKey 通过完整键设置配置
func (m *Manager) setConfigByFullKey(ctx context.Context, fullKey, value string) (err error) {
	ctx, span := otel.StartNamed(ctx, "config.set")
	defer span.End()
	defer otel.RecordErrorPtr(span, &err)
	span.SetAttributes(
		attribute.String("config.key.preview", otel.PreviewString(fullKey, 128)),
		attribute.Int("config.key.len", len(fullKey)),
		attribute.String("config.value.preview", otel.PreviewString(value, 128)),
		attribute.Int("config.value.len", len(value)),
	)
	return m.applyPersistedConfigMutations(
		ctx,
		[]persistedConfigMutation{{FullKey: fullKey, Value: &value}},
		nil,
	)
}

// DeleteConfig 删除配置
func (m *Manager) DeleteConfig(ctx context.Context, key ConfigKey, scope ConfigScope, chatID, openID string) error {
	return m.ApplyConfigMutations(ctx, []ConfigMutation{{
		Key: key, Scope: scope, ChatID: chatID, OpenID: openID, Value: nil,
	}}, nil)
}

// deleteConfigByFullKey 通过完整键删除配置
func (m *Manager) deleteConfigByFullKey(ctx context.Context, fullKey string) (err error) {
	ctx, span := otel.StartNamed(ctx, "config.delete")
	defer span.End()
	defer otel.RecordErrorPtr(span, &err)
	span.SetAttributes(
		attribute.String("config.key.preview", otel.PreviewString(fullKey, 128)),
		attribute.Int("config.key.len", len(fullKey)),
	)
	return m.applyPersistedConfigMutations(
		ctx,
		[]persistedConfigMutation{{FullKey: fullKey}},
		nil,
	)
}

// ApplyConfigMutations validates and atomically persists scoped changes. The
// optional guard runs while all Manager writers are serialized and before the
// database transaction starts.
func (m *Manager) ApplyConfigMutations(
	ctx context.Context,
	mutations []ConfigMutation,
	guard func() error,
) error {
	persisted := make([]persistedConfigMutation, 0, len(mutations))
	seen := make(map[string]struct{}, len(mutations))
	for _, mutation := range mutations {
		if mutation.Key == KeyArkModelOptions && mutation.Value != nil {
			options, err := config.ParseModelOptions(*mutation.Value)
			if err != nil {
				return err
			}
			encoded, err := json.Marshal(options)
			if err != nil {
				return err
			}
			value := string(encoded)
			mutation.Value = &value
		}
		if mutation.Key == "" {
			return fmt.Errorf("config mutation key is required")
		}
		switch mutation.Scope {
		case ScopeGlobal, ScopeChat, ScopeUser:
		default:
			return fmt.Errorf("invalid config mutation scope %q", mutation.Scope)
		}
		fullKey := buildConfigKey(
			mutation.Scope,
			mutation.ChatID,
			mutation.OpenID,
			mutation.Key,
		)
		if _, exists := seen[fullKey]; exists {
			return fmt.Errorf("duplicate config mutation %q", fullKey)
		}
		seen[fullKey] = struct{}{}
		persisted = append(persisted, persistedConfigMutation{
			FullKey: fullKey,
			Value:   mutation.Value,
		})
	}
	return m.applyPersistedConfigMutations(ctx, persisted, guard)
}

func (m *Manager) applyPersistedConfigMutations(
	ctx context.Context,
	mutations []persistedConfigMutation,
	guard func() error,
) error {
	if len(mutations) == 0 {
		return nil
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if guard != nil {
		if err := guard(); err != nil {
			return err
		}
	}
	if m.mutationStore == nil {
		return fmt.Errorf("config mutation store is unavailable")
	}
	if err := m.mutationStore.Apply(ctx, mutations); err != nil {
		return err
	}
	m.mu.Lock()
	for _, mutation := range mutations {
		if mutation.Value == nil {
			delete(m.cache, mutation.FullKey)
			storeConfigValueInTraceCache(ctx, mutation.FullKey, "", false)
			continue
		}
		m.cache[mutation.FullKey] = *mutation.Value
		storeConfigValueInTraceCache(
			ctx,
			mutation.FullKey,
			*mutation.Value,
			true,
		)
	}
	m.mu.Unlock()
	return nil
}

// ==========================================
// 配置列表查询
// ==========================================

// ConfigEntry 配置条目
type ConfigEntry struct {
	Scope  ConfigScope `json:"scope"`
	ChatID string      `json:"chat_id,omitempty"`
	OpenID string      `json:"user_id,omitempty"`
	Key    ConfigKey   `json:"key"`
	Value  string      `json:"value"`
}

// ListConfigs 列出指定作用域的配置
func (m *Manager) ListConfigs(ctx context.Context, scope ConfigScope, chatID, openID string) (entries []ConfigEntry, err error) {
	ctx, span := otel.StartNamed(ctx, "config.list")
	defer span.End()
	defer otel.RecordErrorPtr(span, &err)
	if scope == "" {
		scope = ScopeChat
	}
	prefix := buildConfigListPrefix(scope, chatID, openID)
	span.SetAttributes(
		attribute.String("config.scope", string(scope)),
		attribute.String("config.chat_id", chatID),
		attribute.String("config.user_id", openID),
		attribute.String("config.prefix.preview", otel.PreviewString(prefix, 128)),
	)

	var results []*model.DynamicConfig

	if prefix != "" {
		results, err = query.Q.DynamicConfig.WithContext(ctx).
			Where(query.DynamicConfig.Key.Like(prefix + "%")).
			Find()
	} else {
		results, err = query.Q.DynamicConfig.WithContext(ctx).Find()
	}

	if err != nil {
		return nil, err
	}

	entries = make([]ConfigEntry, 0, len(results))
	for _, cfg := range results {
		if entry, ok := parseConfigKey(cfg.Key, cfg.Value); ok {
			entries = append(entries, entry)
		}
	}
	span.SetAttributes(attribute.Int("config.entries.count", len(entries)))

	return entries, nil
}

// parseConfigKey 解析配置键
func parseConfigKey(fullKey, value string) (ConfigEntry, bool) {
	parts := strings.Split(stripBotNamespace(fullKey), ":")
	if len(parts) < 2 {
		return ConfigEntry{}, false
	}

	scope := ConfigScope(parts[0])
	key := ConfigKey(parts[len(parts)-1])

	switch scope {
	case ScopeGlobal:
		if len(parts) == 2 {
			return ConfigEntry{Scope: scope, Key: key, Value: value}, true
		}
	case ScopeChat:
		if len(parts) == 3 {
			return ConfigEntry{Scope: scope, ChatID: parts[1], Key: key, Value: value}, true
		}
	case ScopeUser:
		if len(parts) == 3 {
			return ConfigEntry{Scope: scope, OpenID: parts[1], Key: key, Value: value}, true
		}
		if len(parts) == 4 {
			return ConfigEntry{Scope: scope, ChatID: parts[1], OpenID: parts[2], Key: key, Value: value}, true
		}
	}
	return ConfigEntry{}, false
}

// ==========================================
// 功能屏蔽管理（支持用户级别）
// ==========================================

// IsFeatureEnabled 检查功能是否启用
// 优先级: chat_user > user > chat > global > legacy function_enablings
// 返回 true 表示启用，false 表示禁用
func (m *Manager) IsFeatureEnabled(ctx context.Context, feature string, defaultEnabled bool, chatID, openID string) (enabled bool) {
	source := "default"
	enabled = defaultEnabled
	defer func() {
		RecordFeatureCheckResult(ctx, feature, enabled, source)
	}()
	// 1. 检查 chat_user 级别
	if chatID != "" && openID != "" {
		if m.isFeatureBlockedAtScope(ctx, ScopeUser, chatID, openID, feature) {
			logs.L().Ctx(ctx).Debug("feature blocked at chat_user level",
				zap.String("feature", feature),
				zap.String("chat_id", chatID),
				zap.String("user_id", openID),
			)
			source = "chat_user"
			enabled = false
			return enabled
		}
	}

	// 2. 检查 user 级别
	if openID != "" {
		if m.isFeatureBlockedAtScope(ctx, ScopeUser, "", openID, feature) {
			logs.L().Ctx(ctx).Debug("feature blocked at user level",
				zap.String("feature", feature),
				zap.String("user_id", openID),
			)
			source = "user"
			enabled = false
			return enabled
		}
	}

	// 3. 检查 chat 级别（使用 dynamic_configs）
	if chatID != "" {
		if m.isFeatureBlockedAtScope(ctx, ScopeChat, chatID, "", feature) {
			logs.L().Ctx(ctx).Debug("feature blocked at chat level",
				zap.String("feature", feature),
				zap.String("chat_id", chatID),
			)
			source = "chat"
			enabled = false
			return enabled
		}
	}

	// 4. 检查 global 级别
	if m.isFeatureBlockedAtScope(ctx, ScopeGlobal, "", "", feature) {
		logs.L().Ctx(ctx).Debug("feature blocked at global level",
			zap.String("feature", feature),
		)
		source = "global"
		enabled = false
		return enabled
	}

	// 5. 兼容检查旧的 function_enablings 表
	if chatID != "" {
		identity := currentBotIdentity()
		if identity.Valid() {
			fcQuery := query.Q.FunctionEnabling.WithContext(ctx).
				Where(query.FunctionEnabling.GuildID.Eq(chatID)).
				Where(query.FunctionEnabling.Function.Eq(feature))
			if identity.AppID != "" {
				fcQuery = fcQuery.Where(query.FunctionEnabling.AppID.Eq(identity.AppID))
			}
			if identity.BotOpenID != "" {
				fcQuery = fcQuery.Where(query.FunctionEnabling.BotOpenID.Eq(identity.BotOpenID))
			}

			fcs, err := fcQuery.Find()

			if err == nil && len(fcs) > 0 {
				fc := fcs[0]
				if fc.Disable {
					logs.L().Ctx(ctx).Debug("feature disabled in legacy table",
						zap.String("feature", feature),
						zap.String("chat_id", chatID),
					)
					source = "legacy"
					enabled = false
					return enabled
				}
			}
		}
	}

	// 6. 返回功能的默认值
	return enabled
}

// FeatureCheckFunc 适配 xhandler.FeatureCheckFunc 的检查函数
func (m *Manager) FeatureCheckFunc() xhandler.FeatureCheckFunc {
	return func(ctx context.Context, featureID string, defaultEnabled bool, chatID, openID string) bool {
		return m.IsFeatureEnabled(ctx, featureID, defaultEnabled, chatID, openID)
	}
}

// isFeatureBlockedAtScope 检查特定作用域是否屏蔽了功能
func (m *Manager) isFeatureBlockedAtScope(ctx context.Context, scope ConfigScope, chatID, openID, feature string) bool {
	key := buildFeatureBlockKey(scope, chatID, openID, feature)
	val, ok := m.getConfigByFullKey(ctx, key)
	if !ok {
		return false
	}
	blocked, _ := strconv.ParseBool(val)
	return blocked
}

// BlockFeature 屏蔽功能
func (m *Manager) BlockFeature(ctx context.Context, feature string, scope ConfigScope, chatID, openID, remark string) error {
	if !IsValidFeature(feature) {
		return fmt.Errorf("invalid feature: %s", feature)
	}

	key := buildFeatureBlockKey(scope, chatID, openID, feature)
	return m.setConfigByFullKey(ctx, key, "true")
}

// UnblockFeature 取消屏蔽功能
func (m *Manager) UnblockFeature(ctx context.Context, feature string, scope ConfigScope, chatID, openID string) error {
	if !IsValidFeature(feature) {
		return fmt.Errorf("invalid feature: %s", feature)
	}

	key := buildFeatureBlockKey(scope, chatID, openID, feature)
	return m.deleteConfigByFullKey(ctx, key)
}

// ListBlockedFeatures 列出被屏蔽的功能
func (m *Manager) ListBlockedFeatures(ctx context.Context, scope ConfigScope, chatID, openID string) ([]string, error) {
	blocked := make([]string, 0)
	for _, f := range m.GetAllFeatures() {
		if !m.IsFeatureEnabled(ctx, f.Name, f.DefaultEnabled, chatID, openID) {
			blocked = append(blocked, f.Name)
		}
	}
	return blocked, nil
}

// DisableFeature 屏蔽功能（兼容旧接口，仅支持 chat 级别）
func (m *Manager) DisableFeature(ctx context.Context, feature string, chatID string) error {
	return m.BlockFeature(ctx, feature, ScopeChat, chatID, "", "")
}

// EnableFeature 启用功能（兼容旧接口，仅支持 chat 级别）
func (m *Manager) EnableFeature(ctx context.Context, feature string, chatID string) error {
	return m.UnblockFeature(ctx, feature, ScopeChat, chatID, "")
}

// BlockFeatureGlobal 全局屏蔽功能
func (m *Manager) BlockFeatureGlobal(ctx context.Context, feature string, remark string) error {
	return m.BlockFeature(ctx, feature, ScopeGlobal, "", "", remark)
}

// UnblockFeatureGlobal 取消全局屏蔽功能
func (m *Manager) UnblockFeatureGlobal(ctx context.Context, feature string) error {
	return m.UnblockFeature(ctx, feature, ScopeGlobal, "", "")
}

// BlockFeatureChat 在指定聊天中屏蔽功能
func (m *Manager) BlockFeatureChat(ctx context.Context, feature, chatID string, remark string) error {
	return m.BlockFeature(ctx, feature, ScopeChat, chatID, "", remark)
}

// UnblockFeatureChat 取消在指定聊天中屏蔽功能
func (m *Manager) UnblockFeatureChat(ctx context.Context, feature, chatID string) error {
	return m.UnblockFeature(ctx, feature, ScopeChat, chatID, "")
}

// BlockFeatureUser 屏蔽指定用户的功能
func (m *Manager) BlockFeatureUser(ctx context.Context, feature, openID string, remark string) error {
	return m.BlockFeature(ctx, feature, ScopeUser, "", openID, remark)
}

// UnblockFeatureUser 取消屏蔽指定用户的功能
func (m *Manager) UnblockFeatureUser(ctx context.Context, feature, openID string) error {
	return m.UnblockFeature(ctx, feature, ScopeUser, "", openID)
}

// BlockFeatureChatUser 在指定聊天中屏蔽指定用户的功能
func (m *Manager) BlockFeatureChatUser(ctx context.Context, feature, chatID, openID string, remark string) error {
	return m.BlockFeature(ctx, feature, ScopeUser, chatID, openID, remark)
}

// UnblockFeatureChatUser 取消在指定聊天中屏蔽指定用户的功能
func (m *Manager) UnblockFeatureChatUser(ctx context.Context, feature, chatID, openID string) error {
	return m.UnblockFeature(ctx, feature, ScopeUser, chatID, openID)
}

// ClearCache 清除缓存
func (m *Manager) ClearCache() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cache = make(map[string]string)
}

// GetAllFeatures 获取所有功能列表
func (m *Manager) GetAllFeatures() []Feature {
	if m.getFeaturesFunc != nil {
		return m.getFeaturesFunc()
	}
	return nil
}

// ==========================================
// 全局便捷函数（保留用于向后兼容）
// ==========================================

var (
	globalManager *Manager
	globalOnce    sync.Once
)

// GetManager 获取配置管理器单例（保留用于向后兼容）
func GetManager() *Manager {
	globalOnce.Do(func() {
		globalManager = NewManager()
	})
	return globalManager
}

// SetGetFeaturesFunc 设置获取功能列表的回调（保留用于向后兼容）
func SetGetFeaturesFunc(fn func() []Feature) {
	GetManager().SetGetFeaturesFunc(fn)
}

// GetAllConfigKeys 获取所有配置键列表
func GetAllConfigKeys() []ConfigKey {
	keys := make([]ConfigKey, 0, len(configDefinitions))
	for _, def := range configDefinitions {
		keys = append(keys, def.Key)
	}
	return keys
}

// GetConfigDescription 获取配置描述
func GetConfigDescription(key ConfigKey) string {
	if def, ok := GetConfigDefinition(key); ok {
		return def.Description
	}
	return "未知配置"
}

// GetAllFeatures 获取所有功能列表（保留用于向后兼容）
func GetAllFeatures() []Feature {
	return GetManager().GetAllFeatures()
}
