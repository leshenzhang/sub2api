//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestLocalAuthCacheIsolation(t *testing.T) {
	ctxkey.ConfigureLocalAuthID(42)
	defer ctxkey.ConfigureLocalAuthID(0)
	repo := &authRepoStub{getByKeyForAuth: func(ctx context.Context, key string) (*APIKey, error) {
		id := int64(42)
		if key == "ordinary" {
			id = 43
		}
		return &APIKey{ID: id, UserID: 2, Status: StatusActive, User: &User{ID: 2, Status: StatusActive}}, nil
	}}
	svc := NewAPIKeyService(repo, nil, nil, nil, nil, nil, &config.Config{})
	local := ctxkey.WithLocalAuth(context.Background())
	_, err := svc.GetByKey(local, "dedicated")
	require.NoError(t, err)
	_, err = svc.GetByKey(context.Background(), "dedicated")
	require.ErrorIs(t, err, ErrAPIKeyNotFound)
	_, err = svc.GetByKey(local, "ordinary")
	require.ErrorIs(t, err, ErrAPIKeyNotFound)
	_, err = svc.GetByKey(context.Background(), "ordinary")
	require.NoError(t, err)
}
