package handlers

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/runtimecontext"
	arktools "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/ark_dal/tools"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db/model"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/db/query"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/lark_dal/larkmsg"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/otel"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/logs"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/utils"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xcommand"
	"github.com/BetaGoRobot/BetaGo-Redefine/pkg/xhandler"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"go.uber.org/zap"
)

const (
	imageListPageSize  = 5
	imageListResultKey = "image_get_result"
)

type imageListStore interface {
	List(context.Context, string) ([]*model.ReactImageMeterial, error)
}

type imageListSender interface {
	Send(ctx context.Context, chatID, replyTo, msgType, content, suffix string) (string, error)
}

type storedImageList struct{}

func (storedImageList) List(ctx context.Context, chatID string) ([]*model.ReactImageMeterial, error) {
	ins := query.Q.ReactImageMeterial
	return ins.WithContext(ctx).Where(ins.GuildID.Eq(chatID)).Find()
}

type nativeImageListSender struct{}

func (nativeImageListSender) Send(ctx context.Context, chatID, replyTo, msgType, content, suffix string) (string, error) {
	if replyTo != "" {
		resp, err := larkmsg.ReplyMsgRawContentType(ctx, replyTo, msgType, content, suffix, false)
		if err != nil {
			return "", err
		}
		if resp == nil || resp.Data == nil || resp.Data.MessageId == nil || *resp.Data.MessageId == "" {
			return "", fmt.Errorf("native material reply succeeded but message_id is empty")
		}
		return *resp.Data.MessageId, nil
	}
	resp, err := larkmsg.CreateMsgRawContentType(ctx, chatID, msgType, content,
		runtimecontext.CapabilityExecutionIdempotencyKey(ctx), suffix)
	if err != nil {
		return "", err
	}
	return createdMessageID(resp)
}

func normalizeImageGetArgs(arg ImageGetArgs) (ImageGetArgs, error) {
	if arg.Page < 0 {
		return ImageGetArgs{}, fmt.Errorf("page must be a positive integer")
	}
	if arg.Page == 0 {
		arg.Page = 1
	}
	return arg, nil
}

func (imageGetHandler) ParseCLI(args []string) (ImageGetArgs, error) {
	argMap, _ := parseArgs(args...)
	arg := ImageGetArgs{}
	if raw, ok := argMap["page"]; ok {
		page, err := strconv.Atoi(raw)
		if err != nil || page < 1 {
			return ImageGetArgs{}, fmt.Errorf("page must be a positive integer")
		}
		arg.Page = page
	}
	return normalizeImageGetArgs(arg)
}

func (imageGetHandler) ParseTool(raw string) (ImageGetArgs, error) {
	var parsed struct {
		Page *int `json:"page"`
	}
	if strings.TrimSpace(raw) != "" {
		if err := utils.UnmarshalStringPre(raw, &parsed); err != nil {
			return ImageGetArgs{}, err
		}
	}
	if parsed.Page == nil {
		return ImageGetArgs{Page: 1}, nil
	}
	if *parsed.Page < 1 {
		return ImageGetArgs{}, fmt.Errorf("page must be a positive integer")
	}
	return ImageGetArgs{Page: *parsed.Page}, nil
}

func (imageGetHandler) ToolSpec() xcommand.ToolSpec {
	return xcommand.ToolSpec{
		Name: "image_get",
		Desc: "分页展示当前群聊的图片素材和表情包，每页最多 5 条原生图片/贴纸消息。只展示用户请求的一页，不要自动遍历后续页。",
		Params: arktools.NewParams("object").AddProp("page", &arktools.Prop{
			Type: "integer", Desc: "页码，从 1 开始，默认第 1 页。用户请求下一页时传下一页页码。",
		}),
		Result: func(meta *xhandler.BaseMetaData) string {
			if meta == nil {
				return ""
			}
			result, _ := meta.GetExtra(imageListResultKey)
			return result
		},
	}
}

func (h imageGetHandler) Handle(ctx context.Context, data *larkim.P2MessageReceiveV1, meta *xhandler.BaseMetaData, arg ImageGetArgs) (err error) {
	ctx, span := otel.Start(ctx)
	defer span.End()
	defer func() { otel.RecordError(span, err) }()
	if runtimecontext.ShouldSuppressCompatibleOutput(ctx) {
		return nil
	}
	chatID := currentChatID(data, meta)
	if chatID == "" {
		return fmt.Errorf("chat_id is required")
	}
	arg, err = normalizeImageGetArgs(arg)
	if err != nil {
		return err
	}
	store, sender := h.store, h.sender
	if store == nil {
		store = storedImageList{}
	}
	if sender == nil {
		sender = nativeImageListSender{}
	}
	items, err := store.List(ctx, chatID)
	if err != nil {
		return fmt.Errorf("load image materials: %w", err)
	}
	// Keep pagination deterministic and never display another chat's material.
	materials := make([]*model.ReactImageMeterial, 0, len(items))
	for _, item := range items {
		if item != nil && item.GuildID == chatID {
			materials = append(materials, item)
		}
	}
	sort.Slice(materials, func(i, j int) bool { return materials[i].FileID < materials[j].FileID })
	send := func(kind, content, suffix string) error {
		messageID, sendErr := sender.Send(ctx, chatID, currentMessageID(data), kind, content, suffix)
		if sendErr != nil {
			return sendErr // Do not retry an uncertain delivery as a new message.
		}
		recordCompatibleReply(ctx, meta, messageID, kind)
		return nil
	}
	pages := (len(materials) + imageListPageSize - 1) / imageListPageSize
	var summary string
	switch {
	case len(materials) == 0:
		summary = "当前群聊还没有登记图片或表情包素材。"
	case arg.Page > pages:
		summary = fmt.Sprintf("素材共 %d 条，共 %d 页，没有第 %d 页。可用 /image get --page=1 返回第一页。", len(materials), pages, arg.Page)
	default:
		start := (arg.Page - 1) * imageListPageSize
		end := min(start+imageListPageSize, len(materials))
		for i, item := range materials[start:end] {
			kind := normalizeImageType(item.Type)
			field := "image_key"
			switch kind {
			case larkim.MsgTypeSticker:
				field = "file_key"
			case larkim.MsgTypeImage:
			default:
				return fmt.Errorf("unsupported material type %q", item.Type)
			}
			if strings.TrimSpace(item.FileID) == "" {
				return fmt.Errorf("material key is empty")
			}
			suffix := fmt.Sprintf("_imageGet_p%d_%s_%s", arg.Page, kind, item.FileID)
			if err := send(kind, utils.MustMarshalString(map[string]string{field: item.FileID}), suffix); err != nil {
				return fmt.Errorf("send material %d on page %d (%d already sent): %w", i+1, arg.Page, i, err)
			}
		}
		summary = fmt.Sprintf("素材共 %d 条，当前第 %d/%d 页，本页展示 %d 条。", len(materials), arg.Page, pages, end-start)
		if arg.Page < pages {
			summary += fmt.Sprintf("\n下一页：/image get --page=%d", arg.Page+1)
		}
	}
	if err := send(larkim.MsgTypeText, larkmsg.NewTextMsgBuilder().Text(summary).Build(), fmt.Sprintf("_imageGet_p%d_summary", arg.Page)); err != nil {
		return fmt.Errorf("send material list receipt: %w", err)
	}
	if meta != nil {
		meta.SetExtra(imageListResultKey, summary)
	}
	logs.L().Ctx(ctx).Info("native image list sent", zap.Int("page", arg.Page), zap.Int("total", len(materials)), zap.String("chat_id", chatID))
	return nil
}
