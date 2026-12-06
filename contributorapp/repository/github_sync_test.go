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

// A contributor created by username only (such as the seeded admin) is linked
// to the fetched numeric ID instead of failing on the username constraint.
func TestSaveGitHubProfile_LinksUsernameOnlyRow(t *testing.T) {
	ctx, pool, repo := newGitHubSyncTestRepo(t)

	_, err := pool.Exec(ctx, `
		INSERT INTO contributors (github_id, github_username, password, role, privacy_mode)
		VALUES (NULL, 'fdaei', 'hash', 'admin', 'anonymous')
	`)
	require.NoError(t, err)

	err = repo.SaveGitHubProfile(ctx, contributor.GitHubProfile{ID: 7, Username: "fdaei", Name: "F", Avatar: "a.png"})
	require.NoError(t, err)

	var (
		n                       int
		githubID                int64
		password, role, privacy string
		name, avatar            string
	)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM contributors`).Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT github_id, password, role, privacy_mode, github_display_name, github_avatar_url
		FROM contributors WHERE github_username = 'fdaei'
	`).Scan(&githubID, &password, &role, &privacy, &name, &avatar))
	require.Equal(t, int64(7), githubID)
	require.Equal(t, "hash", password)
	require.Equal(t, "admin", role)
	require.Equal(t, "anonymous", privacy)
	require.Equal(t, "F", name)
	require.Equal(t, "a.png", avatar)
}

// A username that already belongs to another numeric ID is never taken over.
func TestSaveGitHubProfile_DoesNotClaimUsernameOfOtherID(t *testing.T) {
	ctx, pool, repo := newGitHubSyncTestRepo(t)

	_, err := pool.Exec(ctx, `INSERT INTO contributors (github_id, github_username) VALUES (1, 'taken')`)
	require.NoError(t, err)

	err = repo.SaveGitHubProfile(ctx, contributor.GitHubProfile{ID: 2, Username: "taken"})
	require.Error(t, err)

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
