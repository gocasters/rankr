package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/cachemanager"
	"github.com/gocasters/rankr/pkg/database"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestProfileEditPreservesEmailAndImportCanUpdateIt(t *testing.T) {
	dsn := os.Getenv("RANKR_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set RANKR_TEST_POSTGRES_DSN to run the PostgreSQL regression test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)

	// The temporary table belongs to one PostgreSQL session.
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	_, err = pool.Exec(ctx, `
		CREATE TEMP TABLE contributors (
			id bigint PRIMARY KEY,
			github_id bigint,
			github_username text NOT NULL,
			email text,
			password text NOT NULL DEFAULT '',
			role text NOT NULL DEFAULT 'user',
			is_verified boolean NOT NULL DEFAULT false,
			two_factor_enabled boolean NOT NULL DEFAULT false,
			privacy_mode text NOT NULL DEFAULT 'real',
			display_name text NOT NULL DEFAULT '',
			profile_image text NOT NULL DEFAULT '',
			bio text NOT NULL DEFAULT '',
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now()
		)
	`)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO contributors (id, github_id, github_username, email, bio)
		VALUES (1, 42, 'alice01', 'old@example.com', 'old bio')
	`)
	require.NoError(t, err)

	repo := ContributorRepo{PostgresSQL: &database.Database{Pool: pool}}
	svc := contributor.NewService(
		repo,
		cachemanager.CacheManager{},
		contributor.NewValidator(),
	)

	_, err = svc.UpdateProfile(ctx, contributor.UpdateProfileRequest{
		ID:             1,
		GitHubID:       42,
		GitHubUsername: "alice01",
		DisplayName:    "Alice",
		Bio:            "new bio",
		PrivacyMode:    contributor.PrivacyModeReal,
	})
	require.NoError(t, err)

	var bio, email string
	err = pool.QueryRow(ctx,
		`SELECT bio, email FROM contributors WHERE id = 1`,
	).Scan(&bio, &email)
	require.NoError(t, err)
	require.Equal(t, "new bio", bio)
	require.Equal(t, "old@example.com", email)

	result, err := svc.Upsert(ctx, contributor.UpsertContributorRequest{
		GitHubID:       42,
		GitHubUsername: "alice01",
		DisplayName:    "Alice",
		Email:          "imported@example.com",
		PrivacyMode:    contributor.PrivacyModeReal,
	})
	require.NoError(t, err)
	require.False(t, result.IsNew)

	err = pool.QueryRow(ctx,
		`SELECT email FROM contributors WHERE id = 1`,
	).Scan(&email)
	require.NoError(t, err)
	require.Equal(t, "imported@example.com", email)
}
