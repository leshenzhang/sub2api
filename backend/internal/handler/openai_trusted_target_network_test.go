//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The test adapter redirects the fixed OAuth URL to loopback while retaining the
// actual HTTPUpstream implementation and its request context and body semantics.
type trustedTargetLoopbackUpstream struct {
	service.HTTPUpstream
	target *url.URL
	mu     sync.Mutex
	ids    []int64
}

func (u *trustedTargetLoopbackUpstream) Do(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
	u.mu.Lock()
	u.ids = append(u.ids, id)
	u.mu.Unlock()
	clone := req.Clone(req.Context())
	uri := *req.URL
	uri.Scheme, uri.Host = u.target.Scheme, u.target.Host
	clone.URL = &uri
	clone.Host = ""
	return u.HTTPUpstream.Do(clone, proxy, id, concurrency)
}

func TestResponsesTrustedTargetRealHTTPTransportSinglePOST(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		status int
	}{{"redirect", http.StatusTemporaryRedirect}, {"upstream_failure", 520}} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var methods []string
			var redirected int
			destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				redirected++
				methods = append(methods, r.Method)
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer destination.Close()
			upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				methods = append(methods, r.Method)
				mu.Unlock()
				if tc.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", destination.URL)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"error":{"message":"upstream unavailable"}}`))
			}))
			defer upstreamServer.Close()
			target, err := url.Parse(upstreamServer.URL)
			require.NoError(t, err)
			upstream := &trustedTargetLoopbackUpstream{HTTPUpstream: repository.NewHTTPUpstream(nil), target: target}
			accounts := []service.Account{
				{ID: 1, GroupIDs: []int64{3131}, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "test-token-1"}},
				{ID: 2, GroupIDs: []int64{3131}, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "test-token-2"}},
			}
			handler := newOpenAIImagesSizeRoutingTestHandler(t, accounts, upstream)
			ctx := service.WithOpenAITrustedTargetAccount(context.Background(), 1)
			c, rec := newOpenAIResponsesFailoverTestContext(t, ctx)
			handler.Responses(c)
			require.NotEqual(t, http.StatusOK, rec.Code)
			upstream.mu.Lock()
			ids := append([]int64(nil), upstream.ids...)
			upstream.mu.Unlock()
			mu.Lock()
			gotMethods := append([]string(nil), methods...)
			gotRedirected := redirected
			mu.Unlock()
			require.Equal(t, []int64{1}, ids)
			require.Equal(t, []string{http.MethodPost}, gotMethods)
			require.Zero(t, gotRedirected)
		})
	}
}
