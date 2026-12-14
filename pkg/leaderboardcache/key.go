package leaderboardcache

import "fmt"

// FreshnessKey marks a completed public daily refresh, including an empty board.
func FreshnessKey(projectID uint64) string {
	return fmt.Sprintf("public_leaderboard:project:%d:timeframe:daily:fresh", projectID)
}
