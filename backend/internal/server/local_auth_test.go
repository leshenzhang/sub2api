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

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestLocalAuthRealSockets(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "access.sock")
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local := ctxkey.IsLocalAuth(r.Context())
		target, locked := service.OpenAITrustedTargetAccount(r.Context())
		if r.URL.Path == "/v1/messages" {
			target, locked = service.AnthropicTrustedTargetAccount(r.Context())
		}
		if local != locked || (locked && target != 42) {
			http.Error(w, "target", 403)
			return
		}
		special := r.Header.Get("Authorization") == "Bearer dedicated-test"
		if local != special {
			http.Error(w, "denied", 403)
			return
		}
		w.WriteHeader(204)
	})
	srv, listener, err := NewLocalAuthServer(path, handler, "f7999c9604079d01ff3d6c366807c3c775236f1de7c421b4f98e74d55523d54b", "dedicated-test")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go srv.Serve(listener)
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpServer := &http.Server{Handler: handler}
	defer tcpServer.Close()
	go tcpServer.Serve(tcp)
	unixClient := &http.Client{Timeout: time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	tests := []struct {
		name              string
		local             bool
		method, path, key string
		headers           map[string]string
		want              int
	}{
		{"local responses", true, "POST", "/v1/responses", "local-token-test-0123456789-abcdef", nil, 204},
		{"local messages", true, "POST", "/v1/messages", "local-token-test-0123456789-abcdef", nil, 204},
		{"local ordinary", true, "POST", "/v1/messages", "ordinary-test", nil, 401},
		{"local method", true, "GET", "/v1/responses", "dedicated-test", nil, 404},
		{"local admin", true, "POST", "/api/v1/admin", "dedicated-test", nil, 404},
		{"local alias", true, "POST", "/responses", "dedicated-test", nil, 404},
		{"local upgrade", true, "POST", "/v1/responses", "local-token-test-0123456789-abcdef", map[string]string{"Connection": "upgrade", "Upgrade": "websocket"}, 404},
		{"tcp dedicated spoof", false, "POST", "/v1/responses", "dedicated-test", map[string]string{"X-Forwarded-For": "127.0.0.1", "X-Local-Auth": "true"}, 403},
		{"tcp ordinary", false, "POST", "/v1/responses", "ordinary-test", nil, 204},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, url := http.DefaultClient, "http://"+tcp.Addr().String()+tt.path
			if tt.local {
				client, url = unixClient, "http://unix"+tt.path
			}
			req, err := http.NewRequest(tt.method, url, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+tt.key)
			req.Header.Set("X-Target-Account-ID", "42")
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("got %d want %d", resp.StatusCode, tt.want)
			}
		})
	}
}

func TestLocalAuthTargetValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "access.sock")
	calls := 0
	srv, listener, err := NewLocalAuthServer(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		id, ok := service.OpenAITrustedTargetAccount(r.Context())
		if !ok || id != 42 || r.Header.Get("X-Target-Account-ID") != "" {
			t.Error("invalid trusted target")
		}
		w.WriteHeader(204)
	}), "f7999c9604079d01ff3d6c366807c3c775236f1de7c421b4f98e74d55523d54b", "dedicated-test")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go srv.Serve(listener)
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		name   string
		values []string
		auth   string
		want   int
	}{
		{"valid", []string{"42"}, "local-token-test-0123456789-abcdef", 204},
		{"missing", nil, "local-token-test-0123456789-abcdef", 400},
		{"zero", []string{"0"}, "local-token-test-0123456789-abcdef", 400},
		{"negative", []string{"-1"}, "local-token-test-0123456789-abcdef", 400},
		{"plus", []string{"+1"}, "local-token-test-0123456789-abcdef", 400},
		{"comma", []string{"1,2"}, "local-token-test-0123456789-abcdef", 400},
		{"multiple", []string{"1", "2"}, "local-token-test-0123456789-abcdef", 400},
		{"overflow", []string{"9223372036854775808"}, "local-token-test-0123456789-abcdef", 400},
		{"bad auth", []string{"42"}, "invalid", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest("POST", "http://unix/v1/responses", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+tc.auth)
			for _, v := range tc.values {
				req.Header.Add("X-Target-Account-ID", v)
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
	if calls != 1 {
		t.Fatalf("handler calls: %d", calls)
	}
}
