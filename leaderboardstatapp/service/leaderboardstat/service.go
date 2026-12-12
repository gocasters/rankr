package leaderboardstat

import (
	"context"
	"fmt"
	"github.com/gocasters/rankr/adapter/contributor"
	"github.com/gocasters/rankr/adapter/leaderboardscoring"

	"github.com/gocasters/rankr/adapter/project"
	lbscoring "github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring" //nolint:depguard // TODO(#285 follow-up): use the protobuf leaderboardscoring client types

	"github.com/gocasters/rankr/pkg/cachemanager"
	"github.com/gocasters/rankr/pkg/logger"
	types "github.com/gocasters/rankr/type"

	"log/slog"
	"sort"
	"strconv"
	"time"
)

const (
	leaderboardPageSize  = 100
	leaderboardPagePause = 100 * time.Millisecond
	projectListPageSize  = 100
)

type Repository interface {
	GetContributorTotalScore(ctx context.Context, ID types.ID) (float64, error)
	GetContributorTotalRank(ctx context.Context, ID types.ID) (uint, error)
	GetContributorProjectScores(ctx context.Context, ID types.ID) (map[types.ID]float64, error)
	GetContributorScoreHistory(ctx context.Context, ID types.ID) ([]ScoreRecord, error)
	StoreDailyContributorScores(ctx context.Context, scores []DailyContributorScore) error

	GetPendingDailyScores(ctx context.Context) ([]DailyContributorScore, error)
	UpdateUserProjectScores(ctx context.Context, userProjectScores []UserProjectScore) error
	UpdateGlobalScores(ctx context.Context, userProjectScores []UserProjectScore) error
	MarkDailyScoresAsProcessed(ctx context.Context, scoreIDs []types.ID) error
}

type LeaderboardScoringClient interface {
	GetLeaderboard(ctx context.Context, req *lbscoring.GetLeaderboardRequest) (*lbscoring.GetLeaderboardResponse, error)
	GetVCSUserScoreBreakdown(ctx context.Context, userID string) (leaderboardscoring.UserScoreBreakdownResponse, error)
}

type ProjectClient interface {
	ListProjects(ctx context.Context, req *project.ListProjectsRequest) (*project.ListProjectsResponse, error)
}

type ContributorClient interface {
	GetContributorInfo(ctx context.Context, id types.ID) (contributor.InfoResponse, error)
}

type RedisLeaderboardRepository interface {
	GetPublicLeaderboardPaginated(ctx context.Context, projectID types.ID, page int32, pageSize int32) ([]UserScoreEntry, int64, error)
	SetPublicLeaderboard(ctx context.Context, projectID types.ID, timeframe string, userScores map[int]float64, ttl time.Duration) error
}

type Service struct {
	repository           Repository
	validator            Validator
	cacheManager         cachemanager.CacheManager
	redisLeaderboardRepo RedisLeaderboardRepository
	lbScoringClient      LeaderboardScoringClient
	projectClient        ProjectClient
	contributorClient    ContributorClient
}

func NewService(repo Repository, validator Validator, cacheManger cachemanager.CacheManager, redisLeaderboardRepo RedisLeaderboardRepository, lbClient LeaderboardScoringClient, projectClient ProjectClient, contributorClient ContributorClient) Service {
	return Service{
		repository:           repo,
		validator:            validator,
		cacheManager:         cacheManger,
		redisLeaderboardRepo: redisLeaderboardRepo,
		lbScoringClient:      lbClient,
		projectClient:        projectClient,
		contributorClient:    contributorClient,
	}
}

func (s *Service) GetDailyContributorScores(ctx context.Context) error {
	log := logger.L()
	log.Info("Starting daily contributor scores calculation")

	if s.lbScoringClient == nil {
		return fmt.Errorf("leaderboardscoring client is not initialized")
	}

	if s.projectClient == nil {
		return fmt.Errorf("project client is not initialized")
	}

	projects, err := s.listProjects(ctx)
	if err != nil {
		return err
	}

	var allDailyScores []DailyContributorScore
	for _, proj := range projects {
		if proj.GitRepoID == "" {
			log.Warn("Project has no git_repo_id, skipping",
				slog.String("project_id", proj.ProjectID),
				slog.String("name", proj.Name))
			continue
		}

		projectScores, err := s.getProjectDailyScores(ctx, proj.GitRepoID)
		if err != nil {
			return err
		}

		allDailyScores = append(allDailyScores, projectScores...)
	}

	if len(allDailyScores) == 0 {
		log.Info("No leaderboard data found for daily calculation")
		return nil
	}

	if err := s.repository.StoreDailyContributorScores(ctx, allDailyScores); err != nil {
		return fmt.Errorf("failed to store daily contributor scores: %w", err)
	}

	if errProcess := s.processDailyScoreCalculations(ctx, nil); errProcess != nil { // , allDailyScores
		return fmt.Errorf("failed to process daily score calculations: %w", errProcess)
	}
	// TODO - cache current day scores in anther job
	// TODO - cache key value pattern
	//if err := s.updateCacheAfterDailyCalculation(ctx, allDailyScores); err != nil {
	//	log.Warn("Failed to update cache after daily calculation", slog.String("error", err.Error()))
	//}

	log.Info("Successfully calculated and stored daily contributor scores",
		slog.Int("processed_count", len(allDailyScores)),
	)

	return nil
}

func (s *Service) getProjectDailyScores(ctx context.Context, gitRepoID string) ([]DailyContributorScore, error) {
	log := logger.L()

	var dailyScores []DailyContributorScore
	pageSize := int32(leaderboardPageSize)
	offset := int32(0)

	for {
		getLeaderboardReq := &lbscoring.GetLeaderboardRequest{
			Timeframe: "daily", // TODO - set proper timestamp
			ProjectID: &gitRepoID,
			PageSize:  pageSize,
			Offset:    offset,
		}

		leaderboardRes, err := s.lbScoringClient.GetLeaderboard(ctx, getLeaderboardReq)
		if err != nil {
			return nil, fmt.Errorf("failed to get leaderboard data for project %s at offset %d: %w", gitRepoID, offset, err)
		}

		log.Info("Retrieved leaderboard data",
			slog.String("git_repo_id", gitRepoID),
			slog.Int("row_count", len(leaderboardRes.LeaderboardRows)),
			slog.String("timeframe", leaderboardRes.Timeframe),
		)

		for _, row := range leaderboardRes.LeaderboardRows {
			contributorID, err := strconv.Atoi(row.UserID)
			if err != nil {
				log.Warn("Failed to map user ID to contributor ID",
					slog.String("user_id", row.UserID),
					slog.String("error", err.Error()),
				)
				continue
			}

			rowProjectID := gitRepoID
			if row.ProjectID != nil && *row.ProjectID != "" {
				rowProjectID = *row.ProjectID
			}

			projectID, err := strconv.ParseUint(rowProjectID, 10, 64)
			if err != nil {
				log.Warn("Failed to parse project ID of leaderboard row",
					slog.String("project_id", rowProjectID),
					slog.String("error", err.Error()),
				)
				continue
			}

			dailyScores = append(dailyScores, DailyContributorScore{
				ContributorID: types.ID(contributorID),
				UserID:        row.UserID,
				Score:         float64(row.Score), // TODO - define is score data type float or int
				Rank:          row.Rank,
				Timeframe:     leaderboardRes.Timeframe,
				ProjectID:     types.ID(projectID),
			})
		}

		if len(leaderboardRes.LeaderboardRows) < int(pageSize) {
			return dailyScores, nil
		}

		offset += pageSize

		time.Sleep(leaderboardPagePause)
	}
}

func (s *Service) listProjects(ctx context.Context) ([]project.ProjectItem, error) {
	log := logger.L()

	var allProjects []project.ProjectItem
	projectPageSize := int32(projectListPageSize)
	projectOffset := int32(0)

	for {
		projectsRes, err := s.projectClient.ListProjects(ctx, &project.ListProjectsRequest{
			PageSize: projectPageSize,
			Offset:   projectOffset,
		})
		if err != nil {
			log.Error("Failed to fetch projects from project service",
				slog.Int("offset", int(projectOffset)),
				slog.String("error", err.Error()))
			return nil, fmt.Errorf("failed to fetch projects at offset %d: %w", projectOffset, err)
		}

		if len(projectsRes.Projects) == 0 {
			return allProjects, nil
		}

		allProjects = append(allProjects, projectsRes.Projects...)

		if int32(len(projectsRes.Projects)) < projectPageSize {
			return allProjects, nil
		}

		projectOffset += projectPageSize
	}
}

func (s *Service) processDailyScoreCalculations(ctx context.Context, dailyScores []DailyContributorScore) error {
	log := logger.L()
	log.Info("Starting background processing of daily score calculations")

	var pendingScores []DailyContributorScore
	if dailyScores == nil {
		// Get pending daily scores (status = 0)
		var err error
		pendingScores, err = s.repository.GetPendingDailyScores(ctx)
		if err != nil {
			return fmt.Errorf("failed to get pending daily scores: %w", err)
		}
	} else {
		pendingScores = dailyScores
	}

	if len(pendingScores) == 0 {
		log.Info("No pending daily scores to process")
		return nil
	}

	log.Info("Processing pending daily scores", slog.Int("count", len(pendingScores)))

	userProjectScores, err := s.calculateUserProjectScores(ctx, pendingScores)
	if err != nil {
		return fmt.Errorf("failed to calculate project scores: %w", err)
	}

	if err := s.repository.UpdateUserProjectScores(ctx, userProjectScores); err != nil {
		return fmt.Errorf("failed to update project scores: %w", err)
	}

	if err := s.repository.UpdateGlobalScores(ctx, userProjectScores); err != nil {
		return fmt.Errorf("failed to update global scores: %w", err)
	}

	// Mark daily scores as processed
	scoreIDs := make([]types.ID, len(pendingScores))
	for i, score := range pendingScores {
		if score.ID == 0 {
			continue
		}
		scoreIDs[i] = score.ID
	}

	if len(scoreIDs) == 0 {
		return nil
	}

	if err := s.repository.MarkDailyScoresAsProcessed(ctx, scoreIDs); err != nil {
		return fmt.Errorf("failed to mark daily scores as processed: %w", err)
	}

	//if err := s.updateCacheAfterDailyCalculation(ctx, pendingScores); err != nil {
	//	log.Warn("Failed to update cache after daily calculation", slog.String("error", err.Error()))
	//}

	log.Info("Successfully processed daily score calculations",
		slog.Int("projects_updated", len(userProjectScores)),
	)

	return nil
}

func (s *Service) calculateUserProjectScores(ctx context.Context, dailyScores []DailyContributorScore) ([]UserProjectScore, error) {
	// TODO - Implement project mapping logic
	sortedUserProjects := s.sortDailyScores(dailyScores)

	// to store sums: userID -> projectID -> total score
	userProjectSums := make(map[types.ID]map[types.ID]float64)

	for _, score := range sortedUserProjects {
		if userProjectSums[score.ContributorID] == nil {
			userProjectSums[score.ContributorID] = make(map[types.ID]float64)
		}
		userProjectSums[score.ContributorID][score.ProjectID] += score.Score
	}

	var userProjectScores []UserProjectScore
	for contributorID, projectMap := range userProjectSums {
		for projectID, totalScore := range projectMap {
			userProjectScores = append(userProjectScores, UserProjectScore{
				ContributorID: contributorID, // TODO-  Convert string to types.ID if needed
				ProjectID:     projectID,
				Score:         totalScore,
				Timeframe:     "daily",
				TimeValue:     fmt.Sprintf("%d/%d/%d", time.Now().Year(), time.Now().Month(), time.Now().Day()),
			})
		}
	}

	return userProjectScores, nil
}

func (s *Service) sortDailyScores(dailyScores []DailyContributorScore) []DailyContributorScore {
	sorted := make([]DailyContributorScore, len(dailyScores))
	copy(sorted, dailyScores)

	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ContributorID != sorted[j].ContributorID {
			return sorted[i].ContributorID < sorted[j].ContributorID
		}
		return sorted[i].ProjectID < sorted[j].ProjectID
	})

	return sorted
}

func (s *Service) buildScoreHistory(records []ScoreRecord) map[types.ID][]ScoreEntry {

	history := make(map[types.ID][]ScoreEntry)
	for _, record := range records {
		entry := ScoreEntry{
			Activity: record.Activity,
			Score:    record.Score,
			EarnedAt: record.EarnedAt,
		}
		history[record.ProjectID] = append(history[record.ProjectID], entry)
	}

	return history
}

func (s *Service) GetContributorStats(ctx context.Context, contributorID types.ID) (GetContributorStatResponse, error) {
	totalScore, err := s.repository.GetContributorTotalScore(ctx, contributorID)
	if err != nil {
		return GetContributorStatResponse{}, err
	}
	globalRank, err := s.repository.GetContributorTotalRank(ctx, contributorID)
	if err != nil {
		return GetContributorStatResponse{}, err
	}
	projectsScore, err := s.repository.GetContributorProjectScores(ctx, contributorID)
	if err != nil {
		return GetContributorStatResponse{}, err
	}
	scoreRecords, err := s.repository.GetContributorScoreHistory(ctx, contributorID)
	if err != nil {
		return GetContributorStatResponse{}, err
	}

	scoreHistory := s.buildScoreHistory(scoreRecords)

	contributorInfo, err := s.contributorClient.GetContributorInfo(ctx, contributorID)
	if err != nil {
		return GetContributorStatResponse{}, err
	}

	githubID := strconv.FormatInt(contributorInfo.GitHubID, 10)
	vcsUserScoreBreakdown, err := s.lbScoringClient.GetVCSUserScoreBreakdown(ctx, githubID)
	if err != nil {
		return GetContributorStatResponse{}, err
	}

	return GetContributorStatResponse{
		ContributorID: contributorID,
		GlobalRank:    globalRank,
		TotalScore:    totalScore,
		ProjectsScore: projectsScore,
		ScoreHistory:  scoreHistory,
		ScoreBreakdown: ScoreBreakdown{
			PR:     vcsUserScoreBreakdown.PR,
			Review: vcsUserScoreBreakdown.Review,
			Issue:  vcsUserScoreBreakdown.Issue,
		},
	}, nil
}

/*func (s *Service) GetContributorTotalStats(ctx context.Context, contributorID types.ID) (ContributorTotalStats, error) {
	cacheKey := fmt.Sprintf("contributor:%d:total_stats", contributorID)
	cached, err := s.cacheManager.Get(ctx, cacheKey)
	if err == nil {
		var stats ContributorTotalStats
		if err := json.Unmarshal([]byte(cached), &stats); err == nil {
			return stats, nil
		}
	}

	var stats ContributorTotalStats
	if s.leaderboardScoringRPC != nil {
		rpcResponse, err := s.leaderboardScoringRPC.GetContributorScores(ctx, contributorID)
		if err != nil {
			return ContributorTotalStats{}, fmt.Errorf("RPC call failed: %v", err)
		}
		stats = ContributorTotalStats{
			ContributorID: contributorID,
			GlobalRank:    uint(rpcResponse.GetGlobalRank()),
			TotalScore:    rpcResponse.GetTotalScore(),
			ProjectsScore: convertProtoProjectsScore(rpcResponse.GetProjectScores()),
		}
	} else {
		// Fallback to repository
		totalScore, err := s.repository.GetContributorTotalScore(ctx, contributorID)
		if err != nil {
			return ContributorTotalStats{}, err
		}
		globalRank, err := s.repository.GetContributorTotalRank(ctx, contributorID)
		if err != nil {
			return ContributorTotalStats{}, err
		}
		projectsScore, err := s.repository.GetContributorProjectScores(ctx, contributorID)
		if err != nil {
			return ContributorTotalStats{}, err
		}
		stats = ContributorTotalStats{
			ContributorID: contributorID,
			GlobalRank:    globalRank,
			TotalScore:    totalScore,
			ProjectsScore: projectsScore,
		}
	}

	if b, mErr := json.Marshal(stats); mErr == nil {
		_ = s.cacheManager.Set(ctx, cacheKey, string(b), 5*time.Minute)
	}

	return stats, nil
}*/

func (s *Service) GetPublicLeaderboard(ctx context.Context, projectID types.ID, pageSize int32, page int32) (ProjectScoreList, error) {
	log := logger.L()
	log.Info("GetPublicLeaderboard called")
	if pageSize < 1 {
		return ProjectScoreList{}, fmt.Errorf("page size must be positive, got %d", pageSize)
	}

	userScoreEntries, total, err := s.redisLeaderboardRepo.GetPublicLeaderboardPaginated(ctx, projectID, page, pageSize)
	if err != nil {
		log.Error("Failed to get public leaderboard",
			slog.Uint64("project_id", uint64(projectID)),
			slog.String("error", err.Error()))
		return ProjectScoreList{}, fmt.Errorf("failed to get leaderboard: %w", err)
	}

	if page < 1 {
		page = 1
	}
	startRank := (page-1)*pageSize + 1

	var userScoreList []UserScore
	for i, entry := range userScoreEntries {
		userScoreList = append(userScoreList, UserScore{
			ContributorID: types.ID(entry.UserID),
			Score:         entry.Score,
			Rank:          uint64(startRank + int32(i)),
		})
	}

	totalPages := int32(0)
	if total > 0 {
		totalPages = int32((total + int64(pageSize) - 1) / int64(pageSize))
	}

	return ProjectScoreList{
		ProjectID:  projectID,
		UsersScore: userScoreList,
		Total:      uint64(total),
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	}, nil
}

func (s *Service) SetPublicLeaderboard(ctx context.Context) error {
	log := logger.L()
	log.Info("Starting SetPublicLeaderboard")

	if s.lbScoringClient == nil {
		return fmt.Errorf("leaderboardscoring client is not initialized")
	}

	if s.projectClient == nil {
		return fmt.Errorf("project client is not initialized")
	}

	allProjects, err := s.listProjects(ctx)
	if err != nil {
		return err
	}

	if len(allProjects) == 0 {
		log.Warn("No projects found in project service")
		return nil
	}

	log.Info("Fetched projects from project service", slog.Int("count", len(allProjects)))

	ttl := 3 * time.Minute

	type publicProject struct {
		item project.ProjectItem
		id   types.ID
	}

	// Check every project once and keep the valid ones for both passes.
	var valid []publicProject
	for _, proj := range allProjects {
		if proj.GitRepoID == "" {
			log.Warn("Project has no git_repo_id, skipping",
				slog.String("project_id", proj.ProjectID),
				slog.String("name", proj.Name))
			continue
		}

		gitRepoIDInt, parseErr := strconv.ParseUint(proj.GitRepoID, 10, 64)
		if parseErr != nil {
			log.Error("Failed to parse git_repo_id as uint64",
				slog.String("git_repo_id", proj.GitRepoID),
				slog.String("error", parseErr.Error()))
			continue
		}

		valid = append(valid, publicProject{item: proj, id: types.ID(gitRepoIDInt)})
	}

	// First pass: the public read path only uses the daily key, so refresh
	// daily for every project before the run's deadline is spent on the
	// other timeframes.
	for _, p := range valid {
		s.refreshPublicLeaderboard(ctx, p.item, p.id, lbscoring.Daily.String(), ttl)
	}

	// Second pass: the other timeframes use whatever time is left in the run.
	for _, tf := range lbscoring.Timeframes {
		if tf == lbscoring.Daily {
			continue
		}
		for _, p := range valid {
			s.refreshPublicLeaderboard(ctx, p.item, p.id, tf.String(), ttl)
		}
	}

	log.Info("Public leaderboard updated successfully")
	return nil
}

// refreshPublicLeaderboard reads one project's leaderboard for one timeframe
// from leaderboardscoring and writes it to that timeframe's sorted set.
func (s *Service) refreshPublicLeaderboard(ctx context.Context, proj project.ProjectItem, projectID types.ID, timeframe string, ttl time.Duration) {
	log := logger.L()

	userScores := make(map[int]float64)
	pageSize := int32(100)
	offset := int32(0)
	fetched := 0

	for {
		getLeaderboardReq := &lbscoring.GetLeaderboardRequest{
			Timeframe: timeframe,
			ProjectID: &proj.GitRepoID,
			PageSize:  pageSize,
			Offset:    offset,
		}

		leaderboardRes, err := s.lbScoringClient.GetLeaderboard(ctx, getLeaderboardReq)
		if err != nil {
			log.Error("Failed to get leaderboard data for project",
				slog.String("git_repo_id", proj.GitRepoID),
				slog.String("timeframe", timeframe),
				slog.String("error", err.Error()))
			return
		}

		fetched += len(leaderboardRes.LeaderboardRows)
		for _, row := range leaderboardRes.LeaderboardRows {
			contributorID, err := strconv.Atoi(row.UserID)
			if err != nil {
				log.Warn("Failed to convert user ID",
					slog.String("user_id", row.UserID))
				continue
			}

			userScores[contributorID] = float64(row.Score)
		}

		if len(leaderboardRes.LeaderboardRows) < int(pageSize) {
			break
		}

		offset += pageSize
	}

	// An empty board is cached only when scoring really returned no rows;
	// rows that all failed conversion must not replace the previous board.
	if fetched > 0 && len(userScores) == 0 {
		log.Error("No usable rows for public leaderboard; keeping previous cache",
			slog.String("git_repo_id", proj.GitRepoID),
			slog.String("timeframe", timeframe),
			slog.Int("rows", fetched))
		return
	}

	if err := s.redisLeaderboardRepo.SetPublicLeaderboard(ctx, projectID, timeframe, userScores, ttl); err != nil {
		log.Error("Failed to set public leaderboard in Redis",
			slog.String("git_repo_id", proj.GitRepoID),
			slog.String("timeframe", timeframe),
			slog.String("error", err.Error()))
		return
	}

	log.Info("Updated public leaderboard for project",
		slog.String("git_repo_id", proj.GitRepoID),
		slog.String("name", proj.Name),
		slog.String("timeframe", timeframe),
		slog.Int("total_contributors", len(userScores)),
		slog.String("ttl", ttl.String()))
}
