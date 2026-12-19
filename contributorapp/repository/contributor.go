package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gocasters/rankr/adapter/redis"
	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/database"
	"github.com/gocasters/rankr/pkg/statuscode"
	types "github.com/gocasters/rankr/type"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Config struct {
	CacheEnabled bool   `koanf:"cache_enabled"`
	CachePrefix  string `koanf:"cache_prefix"`
}

type ContributorRepo struct {
	Config      Config
	Logger      *slog.Logger
	PostgresSQL *database.Database
	Cache       *redis.Adapter
}

func NewContributorRepo(config Config, db *database.Database, logger *slog.Logger) contributor.Repository {
	return &ContributorRepo{
		Config:      config,
		Logger:      logger,
		PostgresSQL: db,
	}
}

func (repo ContributorRepo) GetContributorByID(ctx context.Context, id types.ID) (*contributor.Contributor, error) {
	query := "SELECT id, github_id, github_username, email, password, role, is_verified, two_factor_enabled, privacy_mode, display_name, profile_image, bio, created_at, updated_at FROM contributors WHERE id=$1"
	row := repo.PostgresSQL.Pool.QueryRow(ctx, query, id)

	var contrib contributor.Contributor
	var githubID sql.NullInt64
	var email, displayName, profileImage, bio sql.NullString
	err := row.Scan(
		&contrib.ID,
		&githubID,
		&contrib.GitHubUsername,
		&email,
		&contrib.Password,
		&contrib.Role,
		&contrib.IsVerified,
		&contrib.TwoFactor,
		&contrib.PrivacyMode,
		&displayName,
		&profileImage,
		&bio,
		&contrib.CreatedAt,
		&contrib.UpdatedAt,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
			return nil, contributor.ErrNotFoundID
		}
		return nil, fmt.Errorf("error retrieving contributor with id: %d, error: %v", id, err)
	}

	applyNullableContributorFields(&contrib, githubID, email, displayName, profileImage, bio)

	return &contrib, nil
}

func (repo ContributorRepo) GetContributorByGitHubUsername(ctx context.Context, username string) (*contributor.Contributor, error) {
	query := "SELECT id, github_id, github_username, email, password, role, is_verified, two_factor_enabled, privacy_mode, display_name, profile_image, bio, created_at, updated_at FROM contributors WHERE github_username=$1"
	row := repo.PostgresSQL.Pool.QueryRow(ctx, query, username)

	var contrib contributor.Contributor
	var githubID sql.NullInt64
	var email, displayName, profileImage, bio sql.NullString
	err := row.Scan(
		&contrib.ID,
		&githubID,
		&contrib.GitHubUsername,
		&email,
		&contrib.Password,
		&contrib.Role,
		&contrib.IsVerified,
		&contrib.TwoFactor,
		&contrib.PrivacyMode,
		&displayName,
		&profileImage,
		&bio,
		&contrib.CreatedAt,
		&contrib.UpdatedAt,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
			return nil, contributor.ErrNotFoundGithubUsername
		}
		return nil, fmt.Errorf("error retrieving contributor with username: %s, error: %v", username, err)
	}

	applyNullableContributorFields(&contrib, githubID, email, displayName, profileImage, bio)

	return &contrib, nil
}

// mapDuplicate hides the SQL detail of a duplicate GitHub ID or username.
func mapDuplicate(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == statuscode.ErrCodeUniqueViolation {
		return contributor.ErrContributorExists
	}
	return err
}

func (repo ContributorRepo) CreateContributor(ctx context.Context, contributor contributor.Contributor) (*contributor.Contributor, error) {
	query := `
    	INSERT INTO contributors (github_id, github_username, email, password, role, privacy_mode, display_name, profile_image, bio, created_at, updated_at)
    	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
    	RETURNING id, created_at, updated_at;
    `

	createdAt := contributor.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	updatedAt := contributor.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = createdAt
	}

	var id int64
	err := repo.PostgresSQL.Pool.QueryRow(ctx, query,
		nullInt64(contributor.GitHubID),
		contributor.GitHubUsername,
		contributor.Email,
		contributor.Password,
		contributor.Role,
		contributor.PrivacyMode,
		contributor.DisplayName,
		contributor.ProfileImage,
		contributor.Bio,
		createdAt,
		updatedAt,
	).Scan(&id, &contributor.CreatedAt, &contributor.UpdatedAt)

	if err != nil {
		return nil, fmt.Errorf("failed to create contributor: %w", mapDuplicate(err))
	}

	contributor.ID = id
	return &contributor, nil
}

func (repo ContributorRepo) UpdateProfileContributor(ctx context.Context, contri contributor.Contributor) (*contributor.Contributor, error) {
	var updated contributor.Contributor
	var githubID sql.NullInt64

	query := `
		UPDATE contributors
		SET github_id=$1,
		    github_username=$2,
		    display_name=$3,
		    profile_image=$4,
		    bio=$5,
		    privacy_mode=$6,
		    email=$7,
		    updated_at=NOW()
		WHERE id=$8
		RETURNING id, github_id, github_username, display_name, profile_image, bio, privacy_mode, email, created_at, updated_at;
	`

	err := repo.PostgresSQL.Pool.QueryRow(ctx, query,
		nullInt64(contri.GitHubID),
		contri.GitHubUsername,
		contri.DisplayName,
		contri.ProfileImage,
		contri.Bio,
		contri.PrivacyMode,
		contri.Email,
		contri.ID,
	).Scan(
		&updated.ID,
		&githubID,
		&updated.GitHubUsername,
		&updated.DisplayName,
		&updated.ProfileImage,
		&updated.Bio,
		&updated.PrivacyMode,
		&updated.Email,
		&updated.CreatedAt,
		&updated.UpdatedAt,
	)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("no contributor found with id %d", contri.ID)
		}

		return nil, fmt.Errorf("failed to update contributor profile: %w", err)
	}

	if githubID.Valid {
		updated.GitHubID = githubID.Int64
	}

	return &updated, nil
}

func (repo ContributorRepo) UpdateContributorProfileFields(
	ctx context.Context,
	contri contributor.Contributor,
) (*contributor.Contributor, error) {
	const query = `
		UPDATE contributors
		SET github_id = $1,
		    github_username = $2,
		    display_name = $3,
		    profile_image = $4,
		    bio = $5,
		    privacy_mode = $6,
		    updated_at = NOW()
		WHERE id = $7
		RETURNING id, github_id, github_username, display_name,
		          profile_image, bio, privacy_mode, email, created_at, updated_at
	`

	var updated contributor.Contributor
	var githubID sql.NullInt64

	err := repo.PostgresSQL.Pool.QueryRow(ctx, query,
		nullInt64(contri.GitHubID),
		contri.GitHubUsername,
		contri.DisplayName,
		contri.ProfileImage,
		contri.Bio,
		contri.PrivacyMode,
		contri.ID,
	).Scan(
		&updated.ID,
		&githubID,
		&updated.GitHubUsername,
		&updated.DisplayName,
		&updated.ProfileImage,
		&updated.Bio,
		&updated.PrivacyMode,
		&updated.Email,
		&updated.CreatedAt,
		&updated.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("no contributor found with id %d", contri.ID)
		}
		return nil, fmt.Errorf("failed to update contributor profile: %w", err)
	}

	if githubID.Valid {
		updated.GitHubID = githubID.Int64
	}

	return &updated, nil
}

func (repo ContributorRepo) UpdatePassword(ctx context.Context, id types.ID, hashedPassword string) error {
	commandTag, err := repo.PostgresSQL.Pool.Exec(ctx,
		"UPDATE contributors SET password=$1, updated_at=NOW() WHERE id=$2",
		hashedPassword, id,
	)
	if err != nil {
		return fmt.Errorf("failed to update password for contributor %d: %w", id, err)
	}

	if commandTag.RowsAffected() == 0 {
		return fmt.Errorf("no contributor found with id %d", id)
	}

	return nil
}

func nullInt64(v int64) sql.NullInt64 {
	if v == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: v, Valid: true}
}

func applyNullableContributorFields(
	contrib *contributor.Contributor,
	githubID sql.NullInt64,
	email, displayName, profileImage, bio sql.NullString,
) {
	if githubID.Valid {
		contrib.GitHubID = githubID.Int64
	}
	if email.Valid {
		contrib.Email = email.String
	}
	if displayName.Valid {
		contrib.DisplayName = displayName.String
	}
	if profileImage.Valid {
		contrib.ProfileImage = profileImage.String
	}
	if bio.Valid {
		contrib.Bio = bio.String
	}
}

func (repo ContributorRepo) FindByVCSUsernames(ctx context.Context, provider contributor.VcsProvider, usernames []string) ([]*contributor.Contributor, error) {
	if len(usernames) == 0 {
		return []*contributor.Contributor{}, nil
	}

	query := `
		SELECT id, github_id, github_username, COALESCE(email, ''), is_verified, two_factor_enabled,
		       privacy_mode, COALESCE(display_name, ''), COALESCE(profile_image, ''), COALESCE(bio, ''), created_at
		FROM contributors
		WHERE github_username = ANY($1)
	`

	rows, err := repo.PostgresSQL.Pool.Query(ctx, query, usernames)
	if err != nil {
		return nil, fmt.Errorf("failed to find contributors by usernames: %w", err)
	}
	defer rows.Close()

	var contributors []*contributor.Contributor
	for rows.Next() {
		var c contributor.Contributor
		err := rows.Scan(
			&c.ID,
			&c.GitHubID,
			&c.GitHubUsername,
			&c.Email,
			&c.IsVerified,
			&c.TwoFactor,
			&c.PrivacyMode,
			&c.DisplayName,
			&c.ProfileImage,
			&c.Bio,
			&c.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan contributor: %w", err)
		}
		contributors = append(contributors, &c)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating contributors: %w", err)
	}

	return contributors, nil
}
