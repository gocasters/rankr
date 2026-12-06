package http

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"log/slog"
	"math"
	"time"

	pb "github.com/gocasters/rankr/protobuf/golang/contributor/v1"
)

type GitHubProfileLookup interface {
	BatchGetGitHubProfiles(context.Context, []int64) ([]*pb.GitHubProfile, error)
}

func (h Handler) enrichRows(ctx context.Context, projectID uint64, rows []PublicLeaderboardRowResponse) {
	if len(h.pseudonymKey) == 0 || len(rows) == 0 {
		return
	}

	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.UserID != nil && *row.UserID > 0 && *row.UserID <= math.MaxInt64 {
			ids = append(ids, int64(*row.UserID))
		}
	}
	profiles := make(map[uint64]*pb.GitHubProfile, len(ids))
	if len(ids) > 0 {
		query, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		result, err := h.githubProfiles.BatchGetGitHubProfiles(query, ids)
		if err != nil {
			slog.Warn("GitHub leaderboard profile lookup failed", "error", err)
		} else {
			for _, profile := range result {
				profiles[uint64(profile.GetGithubId())] = profile
			}
		}
	}

	for i := range rows {
		row := &rows[i]
		if row.UserID == nil {
			continue
		}
		profile := profiles[*row.UserID]
		if profile.GetPrivacyMode() == "real" {
			row.GitHubUsername = profile.GetGithubUsername()
			row.DisplayName = profile.GetDisplayName()
			row.AvatarURL = profile.GetAvatarUrl()
			continue
		}

		// Scope aliases to the board and keep the underlying GitHub ID private.
		var input [16]byte
		binary.BigEndian.PutUint64(input[:8], projectID)
		binary.BigEndian.PutUint64(input[8:], *row.UserID)
		mac := hmac.New(sha256.New, h.pseudonymKey)
		_, _ = mac.Write(input[:])
		row.DisplayName = "Contributor " + hex.EncodeToString(mac.Sum(nil)[:6])
		row.UserID = nil
	}
}
