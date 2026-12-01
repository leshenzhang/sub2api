package ctxkey

import (
	"context"
	"sync/atomic"
)

type localAuthMarker struct{}

var localAuthID atomic.Int64

// ConfigureLocalAuthID must be called before serving requests.
func ConfigureLocalAuthID(id int64) { localAuthID.Store(id) }
func LocalAuthID() int64            { return localAuthID.Load() }
func WithLocalAuth(ctx context.Context) context.Context {
	return context.WithValue(ctx, localAuthMarker{}, true)
}
func IsLocalAuth(ctx context.Context) bool { v, _ := ctx.Value(localAuthMarker{}).(bool); return v }
