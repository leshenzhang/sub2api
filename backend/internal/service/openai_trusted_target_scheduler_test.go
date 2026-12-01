package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAITrustedTargetScheduling(t *testing.T) {
	group := int64(101)
	accounts := []Account{
		{ID: 1, GroupIDs: []int64{group}, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1},
		{ID: 2, GroupIDs: []int64{group}, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0},
		{ID: 3, GroupIDs: []int64{102}, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1},
		{ID: 4, GroupIDs: []int64{group}, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1},
		{ID: 5, GroupIDs: []int64{group}, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: false, Concurrency: 1},
	}
	svc := &OpenAIGatewayService{accountRepo: schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: accounts}}, cfg: &config.Config{}, concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{})}
	for _, tc := range []struct {
		name     string
		target   int64
		excluded map[int64]struct{}
		want     bool
	}{
		{name: "target admitted", target: 1, want: true},
		{name: "outside group", target: 3},
		{name: "excluded unavailable", target: 1, excluded: map[int64]struct{}{1: {}}},
		{name: "non oauth", target: 4},
		{name: "not schedulable", target: 5},
		{name: "invalid", target: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithOpenAITrustedTargetAccount(context.Background(), tc.target)
			got, _, err := svc.SelectAccountWithSchedulerForCapability(ctx, &group, "", "", "gpt-5.1", tc.excluded, OpenAIUpstreamTransportAny, "", false, false, true)
			if !tc.want {
				require.Error(t, err)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, tc.target, got.Account.ID)
			if got.ReleaseFunc != nil {
				got.ReleaseFunc()
			}
		})
	}
}
