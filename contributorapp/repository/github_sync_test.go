package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/database"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func newGitHubSyncTestRepo(t *testing.T) (context.Context, *pgxpool.Pool, ContributorRepo) {
	t.Helper()
	if testing.Short() {
		t.Skip("PostgreSQL regression test; contributorapp short tests use no database")
	}
	dsn := os.Getenv("RANKR_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set RANKR_TEST_POSTGRES_DSN to run the PostgreSQL regression test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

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
			id bigserial PRIMARY KEY,
			github_id bigint UNIQUE,
			github_username text NOT NULL UNIQUE,
			password text,
			role text NOT NULL DEFAULT 'user',
			privacy_mode text NOT NULL DEFAULT 'real',
			last_github_update timestamptz,
			github_display_name text,
			github_avatar_url text
		)
	`)
	require.NoError(t, err)

	return ctx, pool, ContributorRepo{PostgresSQL: &database.Database{Pool: pool}}
}

// A username-only row (such as the seeded admin, #349) is never linked to a
// GitHub account by username: usernames can change hands, numeric IDs cannot.
func TestSaveGitHubProfile_DoesNotLinkUsernameOnlyRow(t *testing.T) {
	ctx, pool, repo := newGitHubSyncTestRepo(t)

	_, err := pool.Exec(ctx, `
		INSERT INTO contributors (github_id, github_username, password, role)
		VALUES (NULL, 'admin', 'hash', 'admin')
	`)
	require.NoError(t, err)

	err = repo.SaveGitHubProfile(ctx, contributor.GitHubProfile{ID: 7, Username: "admin", Name: "F"})
	require.ErrorIs(t, err, contributor.ErrGitHubUsernameTaken)

	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM contributors WHERE github_id IS NOT NULL`).Scan(&n))
	require.Zero(t, n)
}

// A username that already belongs to another numeric ID is never taken over.
func TestSaveGitHubProfile_DoesNotClaimUsernameOfOtherID(t *testing.T) {
	ctx, pool, repo := newGitHubSyncTestRepo(t)

	_, err := pool.Exec(ctx, `INSERT INTO contributors (github_id, github_username) VALUES (1, 'taken')`)
	require.NoError(t, err)

	err = repo.SaveGitHubProfile(ctx, contributor.GitHubProfile{ID: 2, Username: "taken"})
	require.ErrorIs(t, err, contributor.ErrGitHubUsernameTaken)

	var id int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT github_id FROM contributors WHERE github_username = 'taken'`).Scan(&id))
	require.Equal(t, int64(1), id)
}

// Replaying a known numeric ID still updates it in place.
func TestSaveGitHubProfile_UpdatesKnownID(t *testing.T) {
	ctx, pool, repo := newGitHubSyncTestRepo(t)

	require.NoError(t, repo.SaveGitHubProfile(ctx, contributor.GitHubProfile{ID: 3, Username: "old"}))
	require.NoError(t, repo.SaveGitHubProfile(ctx, contributor.GitHubProfile{ID: 3, Username: "new", Name: "N"}))

	var username, name string
	require.NoError(t, pool.QueryRow(ctx, `SELECT github_username, github_display_name FROM contributors WHERE github_id = 3`).Scan(&username, &name))
	require.Equal(t, "new", username)
	require.Equal(t, "N", name)
}

// Only profiles never synced or older than the cutoff are listed, in ID
// order after the cursor; touching a profile takes it off the list.
func TestStaleGitHubProfilesAndTouch(t *testing.T) {
	ctx, pool, repo := newGitHubSyncTestRepo(t)
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	_, err := pool.Exec(ctx, `
		INSERT INTO contributors (github_id, github_username, last_github_update) VALUES
			(10, 'never', NULL),
			(20, 'old', $1),
			(30, 'fresh', NOW()),
			(NULL, 'admin', NULL)
	`, cutoff.Add(-time.Hour))
	require.NoError(t, err)

	ids, err := repo.StaleGitHubProfiles(ctx, 0, cutoff)
	require.NoError(t, err)
	require.Equal(t, []int64{10, 20}, ids)

	ids, err = repo.StaleGitHubProfiles(ctx, 10, cutoff)
	require.NoError(t, err)
	require.Equal(t, []int64{20}, ids)

	require.NoError(t, repo.TouchGitHubProfile(ctx, 20))
	ids, err = repo.StaleGitHubProfiles(ctx, 0, cutoff)
	require.NoError(t, err)
	require.Equal(t, []int64{10}, ids)
}
