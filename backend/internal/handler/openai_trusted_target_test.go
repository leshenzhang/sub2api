//go:build unit

package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestResponsesTrustedTargetDoesNotFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &openAIResponsesFailoverCancelUpstream{}
	accounts := []service.Account{
		{ID: 1, GroupIDs: []int64{3131}, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "token-1"}},
		{ID: 2, GroupIDs: []int64{3131}, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "token-2"}},
	}
	handler := newOpenAIImagesSizeRoutingTestHandler(t, accounts, upstream)
	ctx := service.WithOpenAITrustedTargetAccount(context.Background(), 1)
	c, rec := newOpenAIResponsesFailoverTestContext(t, ctx)
	handler.Responses(c)
	require.Equal(t, []int64{1}, upstream.calls())
	require.NotEqual(t, http.StatusOK, rec.Code)
}
