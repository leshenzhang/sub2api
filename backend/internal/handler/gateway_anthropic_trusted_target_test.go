//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAnthropicTrustedTargetMessages(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name        string
		schedulable bool
		want        []int64
	}{
		{"upstream error does not switch", true, []int64{9401}},
		{"unschedulable sends nothing", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(9400)
			group := &service.Group{ID: groupID, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard}
			account := func(id int64, schedulable bool) *service.Account {
				return &service.Account{ID: id, Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: schedulable, Concurrency: 1, Credentials: map[string]any{"access_token": "test-token"}, AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: groupID}}}
			}
			target, other := account(9401, tc.schedulable), account(9499, true)
			upstream := &stickyWritebackUpstream{responses: map[int64]func() *http.Response{9401: func() *http.Response {
				return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"invalid input"}}`))}
			}}}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{target, other}}, nil, nil, nil, nil)
			gw := service.NewGatewayService(nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, &stickyWritebackCache{}, cfg, snapshot, nil, service.NewBillingService(cfg, nil), nil, nil, nil, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			h := &GatewayHandler{gatewayService: gw, billingCacheService: billing, cfg: cfg, maxAccountSwitches: 1, concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(&fakeConcurrencyCache{}), SSEPingFormatClaude, 0)}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			ctx := service.WithAnthropicTrustedTargetAccount(context.Background(), target.ID)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4.5","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`)).WithContext(ctx)
			key := &service.APIKey{ID: 9402, UserID: 9403, GroupID: &groupID, Group: group, User: &service.User{ID: 9403, Balance: 100}}
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9403})
			h.Messages(c)
			require.Equal(t, tc.want, upstream.seen)
			require.GreaterOrEqual(t, rec.Code, 400)
		})
	}
}
