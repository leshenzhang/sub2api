package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// NewLocalAuthServer requires an existing private directory owned by the process.
func NewLocalAuthServer(path string, handler http.Handler, tokenHash string, backingKey string) (*http.Server, net.Listener, error) {
	hash, err := hex.DecodeString(tokenHash)
	backingHash := sha256.Sum256([]byte(backingKey))
	if err != nil || len(hash) != sha256.Size || backingKey == "" || subtle.ConstantTimeCompare(hash, backingHash[:]) == 1 {
		return nil, nil, fmt.Errorf("invalid local auth credentials")
	}
	if !filepath.IsAbs(path) {
		return nil, nil, fmt.Errorf("socket path must be absolute")
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	if !dir.IsDir() || dir.Mode().Perm() != 0700 {
		return nil, nil, fmt.Errorf("socket directory must have mode 0700")
	}
	// A private directory prevents other users from accessing the socket before chmod.
	info, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || info.Uid != uint32(os.Geteuid()) {
		return nil, nil, fmt.Errorf("socket directory must be owned by server user")
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		listener.Close()
		return nil, nil, err
	}
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || (r.URL.Path != "/v1/responses" && r.URL.Path != "/v1/messages") || r.URL.RawPath != "" || r.URL.Opaque != "" || r.Header.Get("Upgrade") != "" || strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") || len(auth) < 39 || len(auth) > 4096 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		digest := sha256.Sum256([]byte(auth[7:]))
		if subtle.ConstantTimeCompare(digest[:], hash) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		targets := r.Header.Values("X-Target-Account-ID")
		if len(targets) != 1 || targets[0] == "" || strings.Trim(targets[0], "0123456789") != "" {
			http.Error(w, "invalid target", http.StatusBadRequest)
			return
		}
		target, err := strconv.ParseInt(targets[0], 10, 64)
		if err != nil || target <= 0 {
			http.Error(w, "invalid target", http.StatusBadRequest)
			return
		}
		ctx := r.Context()
		if r.URL.Path == "/v1/messages" {
			ctx = service.WithAnthropicTrustedTargetAccount(ctx, target)
		} else {
			ctx = service.WithOpenAITrustedTargetAccount(ctx, target)
		}
		r = r.WithContext(ctx)
		r.Header.Del("X-Target-Account-ID")
		r.Header.Del("x-api-key")
		r.Header.Del("x-goog-api-key")
		r.Header.Set("Authorization", "Bearer "+backingKey)
		handler.ServeHTTP(w, r)
	})
	return &http.Server{Handler: wrapped, ConnContext: func(ctx context.Context, _ net.Conn) context.Context { return ctxkey.WithLocalAuth(ctx) }}, listener, nil
}
