package leaderboardscoringapp

import (
	"testing"

	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	"github.com/gocasters/rankr/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestScoringConfig(t *testing.T) {
	load := func(t *testing.T) leaderboardscoring.ScoringConfig {
		t.Helper()
		var cfg Config
		require.NoError(t, config.Load(config.Options{
			Prefix:       "LEADERBOARDSCORING_",
			YamlFilePath: "../deploy/leaderboardscoring/production/config.yml",
		}, &cfg))
		return cfg.Scoring
	}

	t.Run("production default is off", func(t *testing.T) {
		cfg := load(t)
		require.Equal(t, leaderboardscoring.ScoringModeOff, cfg.V1)
		require.Empty(t, cfg.ExcludedAccountIDs)
	})

	t.Run("environment overrides", func(t *testing.T) {
		t.Setenv("LEADERBOARDSCORING_SCORING__V1", "shadow")
		t.Setenv("LEADERBOARDSCORING_SCORING__EXCLUDED_ACCOUNT_IDS", "49699333,136622811")
		cfg := load(t)
		require.Equal(t, leaderboardscoring.ScoringModeShadow, cfg.V1)
		require.Equal(t, "49699333,136622811", cfg.ExcludedAccountIDs)
	})

	t.Run("empty exclusion list", func(t *testing.T) {
		t.Setenv("LEADERBOARDSCORING_SCORING__EXCLUDED_ACCOUNT_IDS", "")
		require.Empty(t, load(t).ExcludedAccountIDs)
	})
}
