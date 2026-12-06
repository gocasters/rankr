package repository

import (
	"context"
	"time"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
)

func (repo ContributorRepo) HasGitHubProfile(ctx context.Context, id int64) (bool, error) {
	var exists bool
	err := repo.PostgresSQL.Pool.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM contributors WHERE github_id = $1)", id).Scan(&exists)
	return exists, err
}

func (repo ContributorRepo) SaveGitHubProfile(ctx context.Context, profile contributor.GitHubProfile) error {
	// A row created by username only (github_id NULL, e.g. the seeded admin)
	// is linked to the fetched numeric ID, keeping its local settings. A
	// username already bound to another numeric ID is left alone: the insert
	// below then fails on the username constraint instead of taking it over.
	tag, err := repo.PostgresSQL.Pool.Exec(ctx, `
		UPDATE contributors SET
			github_id = $1,
			github_display_name = $3,
			github_avatar_url = $4,
			last_github_update = NOW()
		WHERE github_username = $2 AND github_id IS NULL
	`, profile.ID, profile.Username, profile.Name, profile.Avatar)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}

	_, err = repo.PostgresSQL.Pool.Exec(ctx, `
		INSERT INTO contributors (github_id, github_username, github_display_name, github_avatar_url, last_github_update)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (github_id) DO UPDATE SET
			github_username = EXCLUDED.github_username,
			github_display_name = EXCLUDED.github_display_name,
			github_avatar_url = EXCLUDED.github_avatar_url,
			last_github_update = EXCLUDED.last_github_update
	`, profile.ID, profile.Username, profile.Name, profile.Avatar)
	return err
}

func (repo ContributorRepo) StaleGitHubProfiles(ctx context.Context, after int64, cutoff time.Time) ([]int64, error) {
	rows, err := repo.PostgresSQL.Pool.Query(ctx, `
		SELECT github_id FROM contributors
		WHERE github_id > $1 AND (last_github_update IS NULL OR last_github_update < $2)
		ORDER BY github_id LIMIT 100
	`, after, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
