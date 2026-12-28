package leaderboardscoring

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRulesV1RetryReturnsSameAwards(t *testing.T) {
	const reviewer, firstPR, cappedPR, laterPR uint64 = 500, 1, dailyReviewCap, dailyReviewCap + 1
	scorer := newScorer(nil)
	for pr := firstPR; pr <= laterPR; pr++ {
		scoreAll(t, scorer, review(reviewer, pr, ReviewStateApproved))
	}
	for pr := firstPR; pr < cappedPR; pr++ {
		require.Len(t, scoreAll(t, scorer, closed(pr, authorID, true)), 2)
	}

	first := scoreAll(t, scorer, closed(cappedPR, authorID, true))
	require.Len(t, first, 2, "the last review within the cap scores")
	require.Len(t, scoreAll(t, scorer, closed(laterPR, authorID, true)), 1, "the next one is over the cap")

	require.Equal(t, first, scoreAll(t, scorer, closed(cappedPR, authorID, true)))
	require.Len(t, scoreAll(t, scorer, closed(laterPR, authorID, true)), 1)
}
