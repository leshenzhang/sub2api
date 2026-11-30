package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBusinessPreviewNativeForward(t *testing.T) {
	for _, tc := range []struct{ plan, tier, want string }{
		{"plus", "priority", ""}, {"business", "flex", "priority"}, {"team", "default", "priority"},
	} {
		t.Run(tc.plan, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("User-Agent", "codex_cli_rs/0.144.1")
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"model\":\"gpt-6.2-sol\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\ndata: [DONE]\n\n")),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{ID: 888, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1, Credentials: map[string]any{"access_token": "oauth-token", "chatgpt_account_id": "test", "plan_type": tc.plan}, Status: StatusActive, Schedulable: true}
			body := []byte(`{"model":"gpt-6.2-sol","stream":false,"instructions":"test","input":"hi","service_tier":"` + tc.tier + `"}`)
			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, tc.want, gjson.GetBytes(upstream.lastBody, "service_tier").String())
			if tc.want == "" {
				require.Nil(t, result.ServiceTier)
			} else {
				require.NotNil(t, result.ServiceTier)
				require.Equal(t, tc.want, *result.ServiceTier)
			}
		})
	}
}

func TestBusinessPreviewGroupPlusAndBusinessPolicy(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkey.Group, &Group{ID: 7, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, ForceOpenAIFast: true})
	plus := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}
	svc := newOpenAIGatewayServiceWithSettings(t, DefaultOpenAIFastPolicySettings())
	out, err := svc.applyOpenAIFastPolicyToBody(ctx, plus, "gpt-6.2-sol", []byte(`{"model":"gpt-6.2-sol"}`))
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(out, "service_tier").Exists())
	business := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "business"}}
	for _, action := range []string{BetaPolicyActionBlock, BetaPolicyActionFilter} {
		settings := &OpenAIFastPolicySettings{Rules: []OpenAIFastPolicyRule{{ServiceTier: OpenAIFastTierAny, Action: action, Scope: BetaPolicyScopeAll}}}
		svc = newOpenAIGatewayServiceWithSettings(t, settings)
		out, err = svc.applyOpenAIFastPolicyToBody(context.Background(), business, "gpt-6.2-sol", []byte(`{"model":"gpt-6.2-sol","service_tier":"flex"}`))
		if action == BetaPolicyActionBlock {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
			require.False(t, gjson.GetBytes(out, "service_tier").Exists())
		}
	}
}

func TestBusinessPreviewDeadlineAndModels(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "business"}}
	deadline := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	require.True(t, businessPromotionApplies(account, "gpt-6.2-sol", time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)))
	for _, model := range []string{"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna"} {
		require.True(t, businessPromotionApplies(account, model, deadline.Add(-time.Nanosecond)), model)
		require.False(t, businessPromotionApplies(account, model, deadline), model)
		require.False(t, businessPromotionApplies(account, model, deadline.Add(time.Nanosecond)), model)
	}
	require.False(t, businessPromotionApplies(account, "gpt-5.5", deadline.Add(-time.Second)))
	account.Credentials["plan_type"] = "team"
	require.True(t, businessPromotionApplies(account, "gpt-6.2-sol", deadline.Add(-time.Second)))
	require.False(t, businessPromotionApplies(account, "gpt-6.2-sol", deadline))
	account.Credentials["plan_type"] = "plus"
	require.False(t, businessPromotionApplies(account, "gpt-6.2-sol", deadline.Add(-time.Second)))
	account.Credentials["plan_type"] = "Business"
	require.False(t, businessPromotionApplies(account, "gpt-6.2-sol", deadline.Add(-time.Second)))
}

func TestBusinessPreviewHTTPAndWS(t *testing.T) {
	ctx := context.Background()
	svc := newOpenAIGatewayServiceWithSettings(t, DefaultOpenAIFastPolicySettings())
	business := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "business"}}
	plus := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}
	businessDefault := ""
	if businessPromotionApplies(business, "gpt-6.2-sol", time.Now()) {
		businessDefault = "priority"
	}
	for _, tc := range []struct {
		account    *Account
		tier, want string
	}{
		{business, ``, businessDefault}, {business, `,"service_tier":"flex"`, businessDefault},
		{plus, ``, ""}, {plus, `,"service_tier":"fast"`, ""}, {plus, `,"service_tier":"ultrafast"`, ""},
	} {
		body := []byte(`{"model":"gpt-6.2-sol"` + tc.tier + `}`)
		out, err := svc.applyOpenAIFastPolicyToBody(ctx, tc.account, "gpt-6.2-sol", body)
		require.NoError(t, err)
		require.Equal(t, tc.want, gjson.GetBytes(out, "service_tier").String())
		frame := []byte(`{"type":"response.create","model":"gpt-6.2-sol"` + tc.tier + `}`)
		out, blocked, err := svc.applyOpenAIFastPolicyToWSResponseCreate(ctx, tc.account, "gpt-6.2-sol", frame)
		require.NoError(t, err)
		require.Nil(t, blocked)
		require.Equal(t, tc.want, gjson.GetBytes(out, "service_tier").String())
	}
}

func TestBusinessPreviewPlusPolicies(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}
	for _, tc := range []struct {
		action  string
		blocked bool
	}{{BetaPolicyActionBlock, true}, {OpenAIFastPolicyActionForcePriority, false}} {
		settings := &OpenAIFastPolicySettings{Rules: []OpenAIFastPolicyRule{{ServiceTier: OpenAIFastTierAny, Action: tc.action, Scope: BetaPolicyScopeAll}}}
		svc := newOpenAIGatewayServiceWithSettings(t, settings)
		body := []byte(`{"model":"gpt-6.2-sol","service_tier":"priority"}`)
		out, err := svc.applyOpenAIFastPolicyToBody(context.Background(), account, "gpt-6.2-sol", body)
		if tc.blocked {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
			require.False(t, gjson.GetBytes(out, "service_tier").Exists())
		}
		frame := []byte(`{"type":"response.create","model":"gpt-6.2-sol","service_tier":"priority"}`)
		out, blocked, err := svc.applyOpenAIFastPolicyToWSResponseCreate(context.Background(), account, "gpt-6.2-sol", frame)
		require.NoError(t, err)
		if tc.blocked {
			require.NotNil(t, blocked)
		} else {
			require.Nil(t, blocked)
			require.False(t, gjson.GetBytes(out, "service_tier").Exists())
		}
	}
}
