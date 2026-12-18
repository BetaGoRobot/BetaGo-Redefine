package ark_dal

import (
	"net/http"
	"testing"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/config"
	"github.com/BetaGoRobot/BetaGo-Redefine/internal/infrastructure/llmusage"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime"
)

func TestMemeQueryHTTPBudgetDoesNotChangeNormalClient(t *testing.T) {
	normal, query := newArkHTTPClient(), newMemeQueryHTTPClient()
	defer normal.CloseIdleConnections()
	defer query.CloseIdleConnections()
	if normal.Timeout != 90*time.Second || query.Timeout != 180*time.Second {
		t.Fatalf("request budgets: normal=%v query=%v", normal.Timeout, query.Timeout)
	}
	normalTransport, queryTransport := normal.Transport.(*http.Transport), query.Transport.(*http.Transport)
	if normalTransport.ResponseHeaderTimeout != 30*time.Second || queryTransport.ResponseHeaderTimeout != 180*time.Second {
		t.Fatalf("header budgets: normal=%v query=%v", normalTransport.ResponseHeaderTimeout, queryTransport.ResponseHeaderTimeout)
	}
	if queryTransport.HTTP2 == nil || queryTransport.HTTP2.PingTimeout <= 0 {
		t.Fatal("query client lost HTTP/2 connection recovery")
	}
}

func TestMemeQueryClientOnlyAppliesToPlanning(t *testing.T) {
	oldClient, oldQuery, oldConfig := client, memeQueryClient, arkConfig
	t.Cleanup(func() { client, memeQueryClient, arkConfig = oldClient, oldQuery, oldConfig })
	client, memeQueryClient, arkConfig = &arkruntime.Client{}, &arkruntime.Client{}, &config.ArkConfig{}
	for _, source := range []string{"meme_reply_query", "chat_reply", "meme_reply_encode", ""} {
		got, _, err := runtimeClientForScope(llmusage.Scope{Source: source})
		want := client
		if source == "meme_reply_query" {
			want = memeQueryClient
		}
		if err != nil || got != want {
			t.Fatalf("source %q used wrong client: err=%v", source, err)
		}
	}
}
