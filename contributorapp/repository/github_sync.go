package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/jackc/pgx/v5/pgconn"
)

func (repo ContributorRepo) HasGitHubProfile(ctx context.Context, id int64) (bool, error) {
	var exists bool
	err := repo.PostgresSQL.Pool.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM contributors WHERE github_id = $1)", id).Scan(&exists)
	return exists, err
}

func (repo ContributorRepo) SaveGitHubProfile(ctx context.Context, profile contributor.GitHubProfile) error {
	// Rows are matched by numeric GitHub ID only. A username can be renamed
	// and re-registered by someone else, so a row that holds the username
	// (with or without an ID, e.g. the seeded admin) is never taken over.
	_, err := repo.PostgresSQL.Pool.Exec(ctx, `
		INSERT INTO contributors (github_id, github_username, github_display_name, github_avatar_url, last_github_update)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (github_id) DO UPDATE SET
			github_username = EXCLUDED.github_username,
			github_display_name = EXCLUDED.github_display_name,
			github_avatar_url = EXCLUDED.github_avatar_url,
			last_github_update = EXCLUDED.last_github_update
	`, profile.ID, profile.Username, profile.Name, profile.Avatar)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "contributors_github_username_key" {
		return fmt.Errorf("%w: %s", contributor.ErrGitHubUsernameTaken, profile.Username)
	}
	return err
}
