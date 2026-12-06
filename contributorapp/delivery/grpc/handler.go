package grpc

import (
	"context"
	"google.golang.org/protobuf/types/known/timestamppb"
	"log/slog"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/logger"
	contributorpb "github.com/gocasters/rankr/protobuf/golang/contributor/v1"
	types "github.com/gocasters/rankr/type"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type githubProfileReader interface {
	GitHubProfiles(context.Context, []int64) ([]contributor.Contributor, error)
}

type Handler struct {
	contributorpb.UnimplementedContributorServiceServer
	svc      contributor.Service
	profiles githubProfileReader
}

func NewHandler(svc contributor.Service, profiles githubProfileReader) Handler {
	return Handler{svc: svc, profiles: profiles}
}

func (h Handler) VerifyPassword(ctx context.Context, req *contributorpb.VerifyPasswordRequest) (*contributorpb.VerifyPasswordResponse, error) {
	if req.GetPassword() == "" {
		return nil, status.Error(codes.InvalidArgument, "password cannot be empty")
	}
	if req.GetContributorId() <= 0 && req.GetGithubUsername() == "" {
		return nil, status.Error(codes.InvalidArgument, "contributor_id or github_username is required")
	}

	contributorID := types.ID(uint64(req.GetContributorId()))
	res, err := h.svc.VerifyPassword(ctx, contributor.VerifyPasswordRequest{
		ID:             contributorID,
		GitHubUsername: req.GetGithubUsername(),
		Password:       req.GetPassword(),
	})
	if err != nil {
		logger.L().Warn("verify_password_failed", "error", err)
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	return &contributorpb.VerifyPasswordResponse{
		Valid:         res.Valid,
		ContributorId: int64(res.ID),
		Role:          res.Role,
	}, nil
}

func (h Handler) GetContributorsByVCS(ctx context.Context, req *contributorpb.GetContributorsByVCSRequest) (*contributorpb.GetContributorsByVCSResponse, error) {
	log := logger.L()
	log.Info("gRPC GetContributorsByVCS request received", slog.Any("request", req))

	if !contributor.IsValidVcsProvider(req.VcsProvider) {
		return nil, status.Errorf(codes.InvalidArgument, "invalid vcs_provider: %s", req.VcsProvider)
	}

	if len(req.Usernames) == 0 {
		return nil, status.Error(codes.InvalidArgument, "usernames cannot be empty")
	}

	serviceReq := contributor.GetContributorsByVCSRequest{
		VcsProvider: contributor.VcsProvider(req.VcsProvider),
		Usernames:   req.Usernames,
	}

	serviceResp, err := h.svc.GetContributorsByVCS(ctx, serviceReq)
	if err != nil {
		log.Error("failed to get contributors by VCS", slog.String("error", err.Error()))
		return nil, status.Error(codes.Internal, "failed to retrieve contributors")
	}

	mappings := make([]*contributorpb.ContributorMapping, 0, len(serviceResp.Contributors))
	for _, c := range serviceResp.Contributors {
		mappings = append(mappings, &contributorpb.ContributorMapping{
			ContributorId: c.ContributorID,
			VcsUsername:   c.VcsUsername,
			VcsUserId:     c.VcsUserID,
		})
	}

	return &contributorpb.GetContributorsByVCSResponse{
		VcsProvider:  string(serviceResp.VcsProvider),
		Contributors: mappings,
	}, nil
}

func (h Handler) GetContributorInfo(ctx context.Context, req *contributorpb.GetContributorInfoRequest) (*contributorpb.GetContributorInfoResponse, error) {
	log := logger.L()
	log.Info("gRPC GetContributorInfo request received", slog.Any("contributor_id", req))

	c, err := h.svc.GetProfile(ctx, types.ID(req.ContributorId))
	if err != nil {
		log.Error("failed to get contributor info by id", slog.Any("error", err))
		return nil, status.Error(codes.Internal, "failed to fetch contributor info")
	}

	return &contributorpb.GetContributorInfoResponse{
		ContributorId:  uint64(c.ID),
		GithubId:       c.GitHubID,
		GithubUsername: c.GitHubUsername,
		DisplayName:    c.DisplayName,
		PrivacyMode:    string(c.PrivacyMode),
		ProfileImage:   c.ProfileImage,
		Bio:            c.Bio,
		CreatedAt:      timestamppb.New(c.CreatedAt),
	}, nil
}

func (h Handler) BatchGetGitHubProfiles(ctx context.Context, req *contributorpb.BatchGetGitHubProfilesRequest) (*contributorpb.BatchGetGitHubProfilesResponse, error) {
	ids := req.GetGithubIds()
	if len(ids) == 0 || len(ids) > 100 {
		return nil, status.Error(codes.InvalidArgument, "provide 1 to 100 GitHub IDs")
	}
	for _, id := range ids {
		if id <= 0 {
			return nil, status.Error(codes.InvalidArgument, "GitHub IDs must be positive")
		}
	}
	profiles, err := h.profiles.GitHubProfiles(ctx, ids)
	if err != nil {
		logger.L().Error("GitHub profile batch lookup failed", "error", err)
		return nil, status.Error(codes.Internal, "failed to fetch GitHub profiles")
	}
	result := &contributorpb.BatchGetGitHubProfilesResponse{}
	for _, p := range profiles {
		row := &contributorpb.GitHubProfile{GithubId: p.GitHubID, PrivacyMode: string(p.PrivacyMode)}
		if p.PrivacyMode == contributor.PrivacyModeReal {
			row.GithubUsername, row.DisplayName, row.AvatarUrl = p.GitHubUsername, p.DisplayName, p.ProfileImage
		}
		result.Profiles = append(result.Profiles, row)
	}
	return result, nil
}
