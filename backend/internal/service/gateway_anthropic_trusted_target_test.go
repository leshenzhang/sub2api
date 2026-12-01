//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAnthropicTrustedTargetSelection(t *testing.T) {
	groupID := int64(1)
	mk := func(accounts []Account) *GatewayService {
		repo := &groupAwareMockAccountRepo{mockAccountRepoForPlatform: &mockAccountRepoForPlatform{}, allAccounts: accounts}
		return &GatewayService{accountRepo: repo, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{1: {ID: 1, Platform: PlatformAnthropic}}}, cfg: testConfig()}
	}
	account := func(id int64, typ string) Account {
		return Account{ID: id, Platform: PlatformAnthropic, Type: typ, Status: StatusActive, Schedulable: true, Concurrency: 2, AccountGroups: []AccountGroup{{GroupID: 1}}}
	}
	t.Run("select target instead of other", func(t *testing.T) {
		s := mk([]Account{account(1, AccountTypeOAuth), account(2, AccountTypeSetupToken)})
		r, err := s.SelectAccountWithLoadAwareness(WithAnthropicTrustedTargetAccount(context.Background(), 2), &groupID, "", "claude-3-5-sonnet-20241022", nil, "", 0)
		require.NoError(t, err)
		require.Equal(t, int64(2), r.Account.ID)
		if r.ReleaseFunc != nil {
			r.ReleaseFunc()
		}
	})
	for _, tc := range []struct {
		name     string
		a        Account
		id       int64
		excluded map[int64]struct{}
	}{
		{"missing", account(1, AccountTypeOAuth), 2, nil},
		{"other group", func() Account {
			a := account(1, AccountTypeOAuth)
			a.AccountGroups = []AccountGroup{{GroupID: 2}}
			return a
		}(), 1, nil},
		{"api key", account(1, AccountTypeAPIKey), 1, nil},
		{"excluded", account(1, AccountTypeOAuth), 1, map[int64]struct{}{1: {}}},
		{"inactive", func() Account { a := account(1, AccountTypeOAuth); a.Status = "disabled"; return a }(), 1, nil},
		{"rate limited", func() Account {
			a := account(1, AccountTypeOAuth)
			until := time.Now().Add(time.Hour)
			a.RateLimitResetAt = &until
			return a
		}(), 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := mk([]Account{tc.a})
			_, err := s.SelectAccountWithLoadAwareness(WithAnthropicTrustedTargetAccount(context.Background(), tc.id), &groupID, "", "claude-3-5-sonnet-20241022", tc.excluded, "", 0)
			require.Error(t, err)
		})
	}
}

type trustedTargetRecorder struct {
	ids    []int64
	status int
}

func (u *trustedTargetRecorder) Do(_ *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	u.ids = append(u.ids, id)
	return &http.Response{StatusCode: u.status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"thinking signature invalid"}}`))}, nil
}
func (u *trustedTargetRecorder) DoWithTLS(r *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(r, proxy, id, concurrency)
}

func TestAnthropicTrustedTargetForwardOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			upstream := &trustedTargetRecorder{status: status}
			svc := newForwardPartialUsageServiceForTest(nil)
			svc.httpUpstream = upstream
			svc.rateLimitService = newRateLimitServiceForTest(&rateLimitAccountRepoStub{})
			account := newAnthropicOAuthAccountForPartialUsageTest()
			body := []byte(`{"model":"claude-3-5-sonnet-latest","messages":[{"role":"user","content":"hello"}],"max_tokens":32}`)
			parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
			require.NoError(t, err)
			ctx := WithAnthropicTrustedTargetAccount(context.Background(), account.ID)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
			_, err = svc.Forward(ctx, c, account, parsed)
			require.Error(t, err)
			require.Equal(t, []int64{account.ID}, upstream.ids)
		})
	}
}
