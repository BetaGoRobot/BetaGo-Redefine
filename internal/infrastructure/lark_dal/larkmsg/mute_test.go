package larkmsg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/mutestate"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/ark_dal"
	infraConfig "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	redisDAL "github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/redis"
	"github.com/alicebob/miniredis/v2"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/redis/go-redis/v9"
)

type muteHTTPTransport struct {
	endpoint *url.URL
	base     http.RoundTripper
}

func (r muteHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	u := *req.URL
	u.Scheme, u.Host = r.endpoint.Scheme, r.endpoint.Host
	clone.URL = &u
	return r.base.RoundTrip(clone)
}

type muteFixture struct {
	redis *miniredis.Miniredis
	mu    sync.Mutex
	posts []string
}

func newMuteFixture(t *testing.T) *muteFixture {
	t.Helper()
	f := &muteFixture{redis: miniredis.RunT(t)}
	oldRedis := redisDAL.RedisClient
	oldConfigPath := os.Getenv("BETAGO_CONFIG_PATH")
	path := filepath.Join(t.TempDir(), "config.toml")
	text := "[lark_config]\napp_id = \"cli_mute_outbound_test\"\napp_secret = \"fixture\"\nbot_open_id = \"ou_mute_bot\"\n[redis_config]\naddr = \"" + f.redis.Addr() + "\"\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BETAGO_CONFIG_PATH", path)
	infraConfig.LoadFile(path)
	client := redis.NewClient(&redis.Options{Addr: f.redis.Addr()})
	redisDAL.RedisClient = client
	oldTransport := http.DefaultTransport
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "fixture_token", "expire": 7200})
			return
		}
		if r.Method == "GET" && strings.Contains(r.URL.Path, "/messages/") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{"chat_id": "oc_muted", "message_id": "om_parent"}}}})
			return
		}
		f.mu.Lock()
		f.posts = append(f.posts, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		// Error responses prevent asynchronous recording from leaving this fixture.
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 230001, "msg": "fixture reached provider"})
	}))
	u, _ := url.Parse(server.URL)
	http.DefaultTransport = muteHTTPTransport{endpoint: u, base: server.Client().Transport}
	t.Cleanup(func() {
		http.DefaultTransport = oldTransport
		server.Close()
		_ = client.Close()
		redisDAL.RedisClient = oldRedis
		if oldConfigPath != "" {
			infraConfig.LoadFile(oldConfigPath)
		}
	})
	f.redis.Set(mutestate.RedisKey("oc_muted"), "1")
	f.redis.SetTTL(mutestate.RedisKey("oc_muted"), time.Hour)
	return f
}

func (f *muteFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.posts)
}

func TestMutedOutboundBlocksAllMessageShapes(t *testing.T) {
	f := newMuteFixture(t)
	ctx := context.Background()
	cases := []struct {
		name string
		send func() error
	}{
		{"create_text", func() error { return CreateMsgTextRaw(ctx, `{"text":"quiet"}`, "om_request", "oc_muted") }},
		{"create_image", func() error {
			_, err := CreateMsgRawContentType(ctx, "oc_muted", "image", `{"image_key":"fixture"}`, "om_request", "_image")
			return err
		}},
		{"reply_text", func() error { _, err := ReplyMsgText(ctx, "quiet", "om_parent", "_mute", false); return err }},
		{"reply_card", func() error { return ReplyRawCard(ctx, "om_parent", `{}`, "_mute", false) }},
		{"patch_text", func() error { return PatchTextMessage(ctx, "om_parent", "quiet") }},
		{"patch_raw_card", func() error { return PatchRawCard(ctx, "om_parent", `{}`) }},
		{"patch_json_card", func() error { return PatchCardJSON(ctx, "om_parent", map[string]any{}) }},
		{"card_entity_update", func() error { return UpdateCardJSONEntity(ctx, "card_unbound", map[string]any{}, 2) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := f.count()
			if err := tc.send(); err == nil {
				t.Fatal("muted output unexpectedly succeeded")
			}
			if got := f.count() - before; got != 0 {
				t.Fatalf("muted output reached provider %d time(s)", got)
			}
		})
	}
}

func TestMuteDoesNotBlockReactionRequests(t *testing.T) {
	f := newMuteFixture(t)
	_, _ = AddReaction(context.Background(), "THUMBSUP", "om_parent")
	if f.count() != 1 {
		t.Fatalf("reaction provider calls = %d, want 1", f.count())
	}
}

func TestMuteExpiryAllowsNextMessage(t *testing.T) {
	f := newMuteFixture(t)
	f.redis.FastForward(2 * time.Hour)
	_ = CreateMsgTextRaw(context.Background(), `{"text":"resumed"}`, "om_request", "oc_muted")
	if f.count() != 1 {
		t.Fatalf("expired mute still blocked provider, calls=%d", f.count())
	}
}

func TestMutedOutboundDoesNotBlockAnotherGroup(t *testing.T) {
	f := newMuteFixture(t)
	_, _ = CreateMsgRawContentType(context.Background(), "oc_other", larkim.MsgTypeText, `{"text":"other group"}`, "om_request", "_other")
	if f.count() != 1 {
		t.Fatalf("another group provider calls = %d, want 1", f.count())
	}
}

func TestMuteMentionAllowsOnlyItsGroupAndDoesNotUnmute(t *testing.T) {
	f := newMuteFixture(t)
	ctx := mutestate.WithTrigger(context.Background(), mutestate.Trigger{ChatID: "oc_muted", MessageID: "om_parent", Mentioned: true})
	_, _ = ReplyMsgText(ctx, "answer only this @", "om_parent", "_mention", false)
	if f.count() != 1 || !f.redis.Exists(mutestate.RedisKey("oc_muted")) {
		t.Fatalf("mention reply did not reach provider or cleared mute: calls=%d", f.count())
	}
	f.redis.Set(mutestate.RedisKey("oc_other"), "1")
	err := CreateMsgTextRaw(ctx, `{"text":"cross group"}`, "om_request", "oc_other")
	if !errors.Is(err, mutestate.ErrMuted) || f.count() != 1 {
		t.Fatalf("mention permission crossed group boundary: error=%v calls=%d", err, f.count())
	}
	mutestate.SuppressCurrent(ctx)
	_, err = ReplyMsgText(context.WithoutCancel(ctx), "ack after setting mute", "om_parent", "_ack", false)
	if !errors.Is(err, mutestate.ErrMuted) || f.count() != 1 {
		t.Fatalf("same turn emitted after enabling mute: error=%v calls=%d", err, f.count())
	}
}

func TestMuteEnteredDuringStreamingStopsLaterContent(t *testing.T) {
	f := newMuteFixture(t)
	f.redis.Del(mutestate.RedisKey("oc_muted"))
	ctx := mutestate.WithTrigger(context.Background(), mutestate.Trigger{ChatID: "oc_muted", MessageID: "om_parent"})
	oldCreate, oldReply := streamingCreateCardEntity, streamingReplyCardEntity
	oldUpdate, oldSettings := streamingUpdateCardContent, streamingSetCardStreaming
	t.Cleanup(func() {
		streamingCreateCardEntity, streamingReplyCardEntity = oldCreate, oldReply
		streamingUpdateCardContent, streamingSetCardStreaming = oldUpdate, oldSettings
	})
	streamingCreateCardEntity = func(context.Context, any) (string, error) { return "card_stream", nil }
	streamingReplyCardEntity = func(context.Context, string, string, string, bool) (*larkim.ReplyMessageResp, error) {
		id := "om_stream"
		return &larkim.ReplyMessageResp{Data: &larkim.ReplyMessageRespData{MessageId: &id}}, nil
	}
	streamingUpdateCardContent = func(context.Context, streamingContentUpdate) error {
		t.Error("content update emitted after mute")
		return nil
	}
	streamingSetCardStreaming = func(context.Context, streamingSettingsUpdate) error { return nil }
	seq := iter.Seq[*ark_dal.ModelStreamRespReasoning](func(yield func(*ark_dal.ModelStreamRespReasoning) bool) {
		if !yield(&ark_dal.ModelStreamRespReasoning{ContentStruct: ark_dal.ContentStruct{Reply: "before mute"}}) {
			return
		}
		f.redis.Set(mutestate.RedisKey("oc_muted"), "1")
		yield(&ark_dal.ModelStreamRespReasoning{ContentStruct: ark_dal.ContentStruct{Reply: "must be suppressed"}})
	})
	mid, chat := "om_parent", "oc_muted"
	_, err := SendAndReplyStreamingCardReturning(ctx, &larkim.EventMessage{MessageId: &mid, ChatId: &chat}, seq, false)
	if !errors.Is(err, mutestate.ErrMuted) {
		t.Fatalf("stream did not stop on fresh mute: %v", err)
	}
}

func TestMutedCardContentAndEphemeralOutputAreBlocked(t *testing.T) {
	f := newMuteFixture(t)
	ctx := mutestate.WithTrigger(context.Background(), mutestate.Trigger{ChatID: "oc_muted", MessageID: "om_parent"})
	rememberOutboundTarget("card", "card_muted", "oc_muted")
	for _, run := range []func() error{
		func() error { return UpdateCardJSONEntity(ctx, "card_muted", map[string]any{}, 2) },
		func() error { return updateStreamingCard(ctx, streamingContentUpdate{CardID: "card_muted"}) },
		func() error { return updateStreamingCardContent(ctx, streamingContentUpdate{CardID: "card_muted"}) },
		func() error { _, err := SendEphemeralCard(ctx, "oc_muted", "ou_actor", map[string]any{}); return err },
		func() error {
			_, err := ReplyCardJSONReturning(ctx, "om_parent", map[string]any{}, "_card", false)
			return err
		},
	} {
		if err := run(); !errors.Is(err, mutestate.ErrMuted) {
			t.Fatalf("muted content not rejected as mute: %v", err)
		}
	}
	if f.count() != 0 {
		t.Fatalf("muted content reached provider %d times", f.count())
	}
}

func TestMessageIDOnlyStreamingReplyRetainsCardTarget(t *testing.T) {
	f := newMuteFixture(t)
	f.redis.Del(mutestate.RedisKey("oc_muted"))
	_, _ = replyStreamingCardEntity(context.Background(), "om_parent", "card_message_only", "_stream", false)
	before := f.count()
	_ = updateStreamingCard(context.Background(), streamingContentUpdate{CardID: "card_message_only", ElementID: streamingReplyElementID, Content: "next chunk", Sequence: 2})
	if f.count() != before+1 {
		t.Fatal("MessageId-only stream lost its verified target before the next update")
	}
}

func TestMessageCacheTrafficDoesNotEvictActiveCard(t *testing.T) {
	f := newMuteFixture(t)
	f.redis.Del(mutestate.RedisKey("oc_muted"))
	rememberOutboundTarget("card", "card_active", "oc_muted")
	for i := 0; i < 5000; i++ {
		rememberOutboundTarget("message", fmt.Sprintf("om_traffic_%d", i), "oc_other")
	}
	_ = updateStreamingCard(context.Background(), streamingContentUpdate{CardID: "card_active", ElementID: streamingReplyElementID, Content: "still active", Sequence: 2})
	if f.count() != 1 {
		t.Fatal("unrelated message traffic evicted active streaming card ownership")
	}
}
