package larkmsg

import (
	"context"
	"errors"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/lark_dal"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/larkeventstore"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/logs"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/utils"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"go.uber.org/zap"
)

func sendCreateMessage(ctx context.Context, req *larkim.CreateMessageReq, receiveIDType, receiveID string, recordContents ...string) (resp *larkim.CreateMessageResp, err error) {
	if err := checkCreateAllowed(ctx, receiveIDType, receiveID); err != nil {
		return nil, err
	}
	resp, err = lark_dal.Client().Im.V1.Message.Create(ctx, req)
	if err != nil {
		logs.L().Ctx(ctx).Error("CreateMessage", zap.Error(err))
		return nil, err
	}
	if !resp.Success() {
		logs.L().Ctx(ctx).Error("CreateMessage", zap.String("respError", resp.Error()))
		return nil, errors.New(resp.Error())
	}
	if resp.Data != nil {
		rememberOutboundTarget("message", utils.AddrOrNil(resp.Data.MessageId), utils.AddrOrNil(resp.Data.ChatId))
		recordOutboundReceipt(ctx, utils.AddrOrNil(resp.Data.MessageId), utils.AddrOrNil(resp.Data.ChatId), func(recordCtx context.Context) { RecordMessage2Opensearch(recordCtx, resp, recordContents...) })
	}
	return resp, nil
}

func sendReplyMessage(ctx context.Context, req *larkim.ReplyMessageReq, messageID string, recordContents ...string) (resp *larkim.ReplyMessageResp, err error) {
	if err := checkReplyAllowed(ctx, messageID); err != nil {
		return nil, err
	}
	resp, err = lark_dal.Client().Im.V1.Message.Reply(ctx, req)
	if err != nil {
		logs.L().Ctx(ctx).Error("ReplyMessage", zap.Error(err))
		return nil, err
	}
	if !resp.Success() {
		logs.L().Ctx(ctx).Error("ReplyMessage", zap.String("Error", larkcore.Prettify(resp.CodeError.Err)))
		return nil, errors.New(resp.Error())
	}
	if resp.Data != nil {
		rememberOutboundTarget("message", utils.AddrOrNil(resp.Data.MessageId), utils.AddrOrNil(resp.Data.ChatId))
		recordOutboundReceipt(ctx, utils.AddrOrNil(resp.Data.MessageId), utils.AddrOrNil(resp.Data.ChatId), func(recordCtx context.Context) { RecordReplyMessage2Opensearch(recordCtx, resp, recordContents...) })
	}
	return resp, nil
}

// A successful provider receipt is the authoritative point to remember group
// ownership. Preserve the caller's trace even if the request was just canceled.
func recordOutboundReceipt(ctx context.Context, messageID, chatID string, record func(context.Context)) {
	ctx = utils.DurableContext(ctx)
	larkeventstore.Default().ObserveMessage(ctx, larkeventstore.CurrentScope(), messageID, chatID, false)
	if record != nil {
		go record(ctx)
	}
}
