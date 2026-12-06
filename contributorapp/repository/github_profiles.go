package repository

import (
	"context"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
)

func (repo ContributorRepo) GitHubProfiles(ctx context.Context, ids []int64) ([]contributor.Contributor, error) {
	rows, err := repo.PostgresSQL.Pool.Query(ctx, `
		SELECT github_id, github_username, privacy_mode,
			COALESCE(NULLIF(display_name, ''), github_display_name, ''),
			COALESCE(NULLIF(profile_image, ''), github_avatar_url, '')
		FROM contributors WHERE github_id = ANY($1)
	`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var profiles []contributor.Contributor
	for rows.Next() {
		var p contributor.Contributor
		if err := rows.Scan(&p.GitHubID, &p.GitHubUsername, &p.PrivacyMode, &p.DisplayName, &p.ProfileImage); err != nil {
			return nil, err
		}
		profiles = append(profiles, p)
	}
	return profiles, rows.Err()
}
