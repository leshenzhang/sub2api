//go:build unit

package server_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type e2eKeys struct {
	service.APIKeyRepository
	group *service.Group
}

func (r e2eKeys) GetByKeyForAuth(_ context.Context, key string) (*service.APIKey, error) {
	if key != "dedicated-test" && key != "ordinary-test" {
		return nil, service.ErrAPIKeyNotFound
	}
	id := int64(42)
	if key == "ordinary-test" {
		id = 43
	}
	return &service.APIKey{ID: id, UserID: 7, Status: service.StatusActive, GroupID: &r.group.ID, Group: r.group, User: &service.User{ID: 7, Status: service.StatusActive, Balance: 100}}, nil
}
func (e2eKeys) UpdateLastUsed(context.Context, int64, time.Time) error { return nil }

type e2eAccounts struct {
	service.AccountRepository
	accounts []service.Account
}

func (r e2eAccounts) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for _, a := range r.accounts {
		if a.ID == id {
			return &a, nil
		}
	}
	return nil, service.ErrNoAvailableAccounts
}
func (r e2eAccounts) ListSchedulableByPlatform(_ context.Context, platform string) ([]service.Account, error) {
	var out []service.Account
	for _, a := range r.accounts {
		if a.Platform == platform && a.IsSchedulable() {
			out = append(out, a)
		}
	}
	return out, nil
}
func (r e2eAccounts) ListSchedulableByGroupIDAndPlatform(_ context.Context, g int64, p string) ([]service.Account, error) {
	var out []service.Account
	for _, a := range r.accounts {
		if a.Platform == p {
			for _, id := range a.GroupIDs {
				if id == g {
					out = append(out, a)
					break
				}
			}
		}
	}
	return out, nil
}
func (r e2eAccounts) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, g int64, ps []string) ([]service.Account, error) {
	var out []service.Account
	for _, p := range ps {
		v, err := r.ListSchedulableByGroupIDAndPlatform(ctx, g, p)
		if err != nil {
			return nil, err
		}
		out = append(out, v...)
	}
	return out, nil
}
func (r e2eAccounts) ListModelAvailabilityCandidates(ctx context.Context, g *int64, ps []string, _ bool) ([]service.Account, error) {
	var out []service.Account
	for _, p := range ps {
		v, _ := r.ListSchedulableByGroupIDAndPlatform(ctx, *g, p)
		out = append(out, v...)
	}
	return out, nil
}

type e2eGroups struct {
	service.GroupRepository
	group *service.Group
}

func (r e2eGroups) GetByID(context.Context, int64) (*service.Group, error)     { return r.group, nil }
func (r e2eGroups) GetByIDLite(context.Context, int64) (*service.Group, error) { return r.group, nil }

type e2eUpstream struct {
	service.HTTPUpstream
	mu     sync.Mutex
	ids    []int64
	status int
}

func (u *e2eUpstream) Do(_ *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.ids = append(u.ids, id)
	u.mu.Unlock()
	return &http.Response{StatusCode: u.status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"test"}}`))}, nil
}
func (u *e2eUpstream) DoWithTLS(r *http.Request, p string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(r, p, id, n)
}

func TestUnixTrustedRoutesE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctxkey.ConfigureLocalAuthID(42)
	defer ctxkey.ConfigureLocalAuthID(0)
	for _, platform := range []string{service.PlatformOpenAI, service.PlatformAnthropic} {
		t.Run(platform, func(t *testing.T) {
			group := &service.Group{ID: 3131, Hydrated: true, Platform: platform, Status: service.StatusActive, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard}
			mk := func(id, g int64) service.Account {
				return service.Account{ID: id, GroupIDs: []int64{g}, AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: g}}, Platform: platform, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1, Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-account"}}
			}
			repo := e2eAccounts{accounts: []service.Account{mk(1, 3131), mk(2, 3131), mk(3, 9999)}}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Gateway.MaxBodySize = 1 << 20
			cfg.Gateway.TextMaxBodySize = 1 << 20
			upstream := &e2eUpstream{status: 400}
			keys := service.NewAPIKeyService(e2eKeys{group: group}, nil, nil, nil, nil, nil, cfg)
			billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			defer billing.Stop()
			concurrency := service.NewConcurrencyService(nil)
			openSvc := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil)
			claudeSvc := service.NewGatewayService(repo, e2eGroups{group: group}, nil, nil, nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			oh := handler.NewOpenAIGatewayHandler(openSvc, concurrency, billing, keys, nil, nil, nil, nil, cfg)
			ch := handler.NewGatewayHandler(claudeSvc, openSvc, nil, nil, nil, concurrency, billing, nil, keys, nil, nil, nil, nil, cfg, nil)
			router := gin.New()
			router.Use(gin.Recovery())
			routes.RegisterGatewayRoutes(router, &handler.Handlers{Gateway: ch, OpenAIGateway: oh}, middleware.NewAPIKeyAuthMiddleware(keys, nil, cfg), keys, nil, nil, nil, nil, cfg)
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "s.sock")
			srv, listener, err := server.NewLocalAuthServer(path, router, "f7999c9604079d01ff3d6c366807c3c775236f1de7c421b4f98e74d55523d54b", "dedicated-test")
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			go srv.Serve(listener)
			client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", path)
			}}}
			defer client.CloseIdleConnections()
			endpoint, body := "/v1/responses", `{"model":"gpt-5.1","stream":false,"input":"hello"}`
			if platform == service.PlatformAnthropic {
				endpoint, body = "/v1/messages", `{"model":"claude-sonnet-4.5","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`
			}
			req, _ := http.NewRequest("POST", "http://unix"+endpoint, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer local-token-test-0123456789-abcdef")
			req.Header.Set("X-Target-Account-ID", "1")
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			upstream.mu.Lock()
			defer upstream.mu.Unlock()
			if fmt.Sprint(upstream.ids) != "[1]" {
				t.Fatalf("status=%d body=%s upstream=%v", resp.StatusCode, data, upstream.ids)
			}
		})
	}
}

type e2eBillingCache struct {
	service.BillingCache
	mu           sync.Mutex
	balanceCalls int
}

func (c *e2eBillingCache) GetUserBalance(context.Context, int64) (float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.balanceCalls++
	return 100, nil
}
func (e2eBillingCache) GetUserPlatformQuotaCache(context.Context, int64, string) (*service.UserPlatformQuotaCacheEntry, bool, error) {
	return nil, false, nil
}
func (e2eBillingCache) ReserveInflightBalance(context.Context, int64, string, float64, float64, time.Duration) (bool, float64, error) {
	return true, 0, nil
}
func (e2eBillingCache) ReleaseInflightBalance(context.Context, int64, string) error { return nil }

type e2eCompositeRoutes struct {
	service.CompositeModelRouteRepository
	routes []service.CompositeModelRoute
}

func (r e2eCompositeRoutes) ListByGroup(_ context.Context, group int64, _ bool) ([]service.CompositeModelRoute, error) {
	if group != 3131 {
		return nil, nil
	}
	return r.routes, nil
}

func TestUnixCompositeStandardSingleKeyE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctxkey.ConfigureLocalAuthID(42)
	defer ctxkey.ConfigureLocalAuthID(0)
	group := &service.Group{ID: 3131, Hydrated: true, Platform: service.PlatformComposite, Status: service.StatusActive, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard}
	mk := func(id, g int64, platform string) service.Account {
		return service.Account{ID: id, GroupIDs: []int64{g}, AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: g}}, Platform: platform, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1, Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-account"}}
	}
	repo := e2eAccounts{accounts: []service.Account{mk(1, 3131, service.PlatformAnthropic), mk(2, 3131, service.PlatformAnthropic), mk(3, 9999, service.PlatformAnthropic), mk(4, 3131, service.PlatformOpenAI), mk(5, 3131, service.PlatformOpenAI), mk(6, 9999, service.PlatformOpenAI)}}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.MaxBodySize = 1 << 20
	cfg.Gateway.TextMaxBodySize = 1 << 20
	upstream := &e2eUpstream{status: 400}
	keys := service.NewAPIKeyService(e2eKeys{group: group}, nil, nil, nil, nil, nil, cfg)
	cache := &e2eBillingCache{}
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	defer billing.Stop()
	concurrency := service.NewConcurrencyService(nil)
	openSvc := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil)
	claudeSvc := service.NewGatewayService(repo, e2eGroups{group: group}, nil, nil, nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	oh := handler.NewOpenAIGatewayHandler(openSvc, concurrency, billing, keys, nil, nil, nil, nil, cfg)
	ch := handler.NewGatewayHandler(claudeSvc, openSvc, nil, nil, nil, concurrency, billing, nil, keys, nil, nil, nil, nil, cfg, nil)
	resolver := service.NewCompositeRouteResolver(e2eCompositeRoutes{routes: []service.CompositeModelRoute{
		{GroupID: 3131, PublicModel: "claude-sonnet-4.5", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformAnthropic, Endpoint: service.CompositeRouteEndpointAny, UpstreamModel: "claude-sonnet-4.5", Enabled: true},
		{GroupID: 3131, PublicModel: "gpt-5.1", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformOpenAI, Endpoint: service.CompositeRouteEndpointAny, UpstreamModel: "gpt-5.1", Enabled: true},
	}})
	router := gin.New()
	router.Use(gin.Recovery())
	routes.RegisterGatewayRoutes(router, &handler.Handlers{Gateway: ch, OpenAIGateway: oh}, middleware.NewAPIKeyAuthMiddleware(keys, nil, cfg), keys, nil, nil, nil, resolver, cfg)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s.sock")
	srv, listener, err := server.NewLocalAuthServer(path, router, "f7999c9604079d01ff3d6c366807c3c775236f1de7c421b4f98e74d55523d54b", "dedicated-test")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go srv.Serve(listener)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		name, endpoint, body, target string
		want                         int64
	}{
		{"claude", "/v1/messages", `{"model":"claude-sonnet-4.5","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`, "1", 1},
		{"gpt", "/v1/responses", `{"model":"gpt-5.1","stream":false,"input":"hello"}`, "4", 4},
		{"claude_cross_group", "/v1/messages", `{"model":"claude-sonnet-4.5","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`, "3", 0},
		{"gpt_cross_group", "/v1/responses", `{"model":"gpt-5.1","stream":false,"input":"hello"}`, "6", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream.mu.Lock()
			upstream.ids = nil
			upstream.mu.Unlock()
			cache.mu.Lock()
			before := cache.balanceCalls
			cache.mu.Unlock()
			req, err := http.NewRequest("POST", "http://unix"+tc.endpoint, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer local-token-test-0123456789-abcdef")
			req.Header.Set("X-Target-Account-ID", tc.target)
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			upstream.mu.Lock()
			defer upstream.mu.Unlock()
			if tc.want == 0 {
				if len(upstream.ids) != 0 || resp.StatusCode < 400 {
					t.Fatalf("status=%d body=%s upstream=%v", resp.StatusCode, data, upstream.ids)
				}
				return
			}
			if fmt.Sprint(upstream.ids) != fmt.Sprintf("[%d]", tc.want) {
				t.Fatalf("status=%d body=%s upstream=%v", resp.StatusCode, data, upstream.ids)
			}
			cache.mu.Lock()
			calls := cache.balanceCalls
			cache.mu.Unlock()
			if calls <= before {
				t.Fatal("标准模式未检查余额")
			}
		})
	}
}
