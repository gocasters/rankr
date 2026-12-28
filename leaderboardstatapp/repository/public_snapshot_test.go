package repository

import (
	"testing"

	"github.com/go-redis/redismock/v9"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestDailyLeaderboardCountAndRowsUseOneTransaction(t *testing.T) {
	client, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = client.Close() })
	const key = "public_leaderboard:project:5001:timeframe:daily"
	mock.ExpectTxPipeline()
	mock.ExpectZCard(key).SetVal(21)
	mock.ExpectZRevRangeWithScores(key, 0, 0).SetVal([]redis.Z{{Member: "101", Score: 12}})
	mock.ExpectTxPipelineExec()

	rows, total, err := NewRedisLeaderboardRepository(client).GetPublicLeaderboardPaginated(t.Context(), 5001, 1, 1)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, int64(21), total)
	require.Len(t, rows, 1)
	require.Equal(t, 101, rows[0].UserID)
	require.Equal(t, 12.0, rows[0].Score)
}
