package server

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type localAuthRepo struct{ service.APIKeyRepository }

func (localAuthRepo) GetByKeyForAuth(_ context.Context, key string) (*service.APIKey, error) {
	id := int64(0)
	switch key {
	case "dedicated-test":
		id = 42
	case "ordinary-test":
		id = 43
	default:
		return nil, service.ErrAPIKeyNotFound
	}
	return &service.APIKey{ID: id, UserID: 7, Status: service.StatusActive, User: &service.User{ID: 7, Status: service.StatusActive}}, nil
}
func (localAuthRepo) UpdateLastUsed(context.Context, int64, time.Time) error { return nil }

func TestLocalAuthRealSocketsWithAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctxkey.ConfigureLocalAuthID(42)
	defer ctxkey.ConfigureLocalAuthID(0)
	cfg := &config.Config{RunMode: config.RunModeSimple}
	svc := service.NewAPIKeyService(localAuthRepo{}, nil, nil, nil, nil, nil, cfg)
	r := gin.New()
	ordinary := gin.HandlerFunc(middleware.NewAPIKeyAuthMiddleware(svc, nil, cfg))
	google := middleware.APIKeyAuthGoogle(svc, cfg)
	done := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	r.POST("/v1/responses", ordinary, done)
	r.POST("/v1/messages", ordinary, done)
	r.GET("/v1/responses", ordinary, done)
	r.POST("/v1beta/models", google, done)
	r.POST("/api/v1/admin", done)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "access.sock")
	localServer, localListener, err := NewLocalAuthServer(path, r, "f7999c9604079d01ff3d6c366807c3c775236f1de7c421b4f98e74d55523d54b", "dedicated-test")
	if err != nil {
		t.Fatal(err)
	}
	defer localServer.Close()
	go localServer.Serve(localListener)
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpServer := &http.Server{Handler: r}
	defer tcpServer.Close()
	go tcpServer.Serve(tcp)
	unixClient := &http.Client{Timeout: time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	defer unixClient.CloseIdleConnections()
	cases := []struct {
		name                      string
		local                     bool
		method, path, header, key string
		spoof                     bool
		want                      int
	}{
		{"unix responses dedicated", true, "POST", "/v1/responses", "Authorization", "local-token-test-0123456789-abcdef", false, 204},
		{"unix messages dedicated", true, "POST", "/v1/messages", "Authorization", "local-token-test-0123456789-abcdef", false, 204},
		{"unix ordinary key", true, "POST", "/v1/responses", "Authorization", "ordinary-test", false, 401},
		{"unix missing key", true, "POST", "/v1/messages", "Authorization", "", false, 401},
		{"unix method", true, "GET", "/v1/responses", "Authorization", "dedicated-test", false, 404},
		{"unix google path", true, "POST", "/v1beta/models", "x-goog-api-key", "dedicated-test", false, 404},
		{"unix admin", true, "POST", "/api/v1/admin", "Authorization", "dedicated-test", false, 404},
		{"tcp ordinary auth local token", false, "POST", "/v1/responses", "Authorization", "local-token-test-0123456789-abcdef", true, 401},
		{"tcp google auth local token", false, "POST", "/v1beta/models", "x-goog-api-key", "local-token-test-0123456789-abcdef", true, 401},
		{"unix backing key denied", true, "POST", "/v1/responses", "Authorization", "dedicated-test", false, 401},
		{"tcp ordinary auth dedicated spoof", false, "POST", "/v1/responses", "Authorization", "dedicated-test", true, 401},
		{"tcp google auth dedicated spoof", false, "POST", "/v1beta/models", "x-goog-api-key", "dedicated-test", true, 401},
		{"tcp ordinary auth ordinary", false, "POST", "/v1/responses", "Authorization", "ordinary-test", false, 204},
		{"tcp google auth ordinary", false, "POST", "/v1beta/models", "x-goog-api-key", "ordinary-test", false, 204},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, url := http.DefaultClient, "http://"+tcp.Addr().String()+tc.path
			if tc.local {
				client, url = unixClient, "http://unix"+tc.path
			}
			req, err := http.NewRequest(tc.method, url, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-Target-Account-ID", "42")
			if tc.key != "" {
				key := tc.key
				if tc.header == "Authorization" {
					key = "Bearer " + key
				}
				req.Header.Set(tc.header, key)
			}
			if tc.spoof {
				req.Header.Set("X-Forwarded-For", "127.0.0.1")
				req.Header.Set("X-Local-Auth", "true")
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("got %d want %d", resp.StatusCode, tc.want)
			}
		})
	}
}
