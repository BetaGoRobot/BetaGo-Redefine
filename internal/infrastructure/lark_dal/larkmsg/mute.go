package larkmsg

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/botidentity"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/mutestate"
	appdb "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/lark_dal"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

type outboundTargetKey struct{}

type outboundOwnership struct {
	chat string
	kind string
	at   time.Time
}

// Ownership only saves already verified targets; it never stores mention grants.
// Message entries are capacity bounded. Card entries survive message traffic
// and expire after 24 hours, so active streams cannot lose their target.
var outboundOwners = struct {
	sync.Mutex
	items map[string]outboundOwnership
}{items: make(map[string]outboundOwnership)}

func rememberOutboundTarget(kind, id, chat string) {
	if id == "" || chat == "" {
		return
	}
	outboundOwners.Lock()
	defer outboundOwners.Unlock()
	if len(outboundOwners.items) >= 4096 {
		var oldestKey string
		var oldest time.Time
		for key, entry := range outboundOwners.items {
			if time.Since(entry.at) >= 24*time.Hour {
				delete(outboundOwners.items, key)
				continue
			}
			// Message misses can use the durable locator. Cards have no reverse
			// lookup API, so unrelated message churn must not evict them.
			if entry.kind != "card" && (oldestKey == "" || entry.at.Before(oldest)) {
				oldestKey, oldest = key, entry.at
			}
		}
		if oldestKey != "" {
			delete(outboundOwners.items, oldestKey)
		}
	}
	key := botidentity.Current().NamespaceKey("outbound", kind, id)
	outboundOwners.items[key] = outboundOwnership{chat: chat, kind: kind, at: time.Now()}
}

func rememberedOutboundTarget(kind, id string) string {
	key := botidentity.Current().NamespaceKey("outbound", kind, id)
	outboundOwners.Lock()
	defer outboundOwners.Unlock()
	if entry, ok := outboundOwners.items[key]; ok {
		if time.Since(entry.at) < 24*time.Hour {
			return entry.chat
		}
		delete(outboundOwners.items, key)
	}
	return ""
}

func outboundContextChat(ctx context.Context) string {
	if target, _ := ctx.Value(outboundTargetKey{}).(string); target != "" {
		return target
	}
	if trigger, ok := mutestate.TriggerFromContext(ctx); ok {
		return trigger.ChatID
	}
	return ""
}

func checkOutboundContext(ctx context.Context) error {
	if chat := outboundContextChat(ctx); chat != "" {
		return mutestate.Check(ctx, chat)
	}
	return nil
}

func checkCreateAllowed(ctx context.Context, receiveIDType, receiveID string) error {
	if receiveIDType == "" || receiveIDType == larkim.CreateMessageV1ReceiveIDTypeChatId {
		return mutestate.Check(ctx, receiveID)
	}
	return checkOutboundContext(ctx)
}

func outboundMessageChat(ctx context.Context, messageID string) (string, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return "", errors.New("outbound target message id is required")
	}
	if trigger, ok := mutestate.TriggerFromContext(ctx); ok && trigger.MessageID == messageID && trigger.ChatID != "" {
		return trigger.ChatID, nil
	}
	if chat := rememberedOutboundTarget("message", messageID); chat != "" {
		return chat, nil
	}
	// Production already records bot-scoped message ownership here. Read that
	// local evidence first, without depending on the optional recorder package.
	if database := appdb.DB(); database != nil {
		identity := botidentity.Current()
		var row struct{ ChatID string }
		lookupCtx, cancel := context.WithTimeout(ctx, time.Second)
		err := appdb.WithoutQueryCache(database.WithContext(lookupCtx)).Table("lark_message_locations").
			Select("chat_id").Where("app_id = ? AND bot_open_id = ? AND message_id = ?", identity.AppID, identity.BotOpenID, messageID).
			Limit(1).Scan(&row).Error
		cancel()
		if err == nil && row.ChatID != "" {
			rememberOutboundTarget("message", messageID, row.ChatID)
			return row.ChatID, nil
		}
	}
	// This only serves background/old messages without verified ingress or a
	// local receipt. Missing ownership must never grant the @ exception.
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := lark_dal.Client().Im.V1.Message.Get(lookupCtx, larkim.NewGetMessageReqBuilder().MessageId(messageID).Build())
	if err != nil {
		return "", err
	}
	if !resp.Success() || resp.Data == nil || len(resp.Data.Items) != 1 || resp.Data.Items[0].ChatId == nil || *resp.Data.Items[0].ChatId == "" {
		return "", errors.New("outbound target chat could not be verified")
	}
	chat := *resp.Data.Items[0].ChatId
	rememberOutboundTarget("message", messageID, chat)
	return chat, nil
}

func checkReplyAllowed(ctx context.Context, messageID string) error {
	chat, err := outboundMessageChat(ctx, messageID)
	if err != nil {
		return err
	}
	return mutestate.Check(ctx, chat)
}

func checkCardUpdateAllowed(ctx context.Context, cardID string) error {
	chat := rememberedOutboundTarget("card", cardID)
	if chat == "" {
		return errors.New("outbound card chat could not be verified")
	}
	return mutestate.Check(ctx, chat)
}
