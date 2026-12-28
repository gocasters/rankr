package leaderboardscoring

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/gocasters/rankr/pkg/logger"
	"github.com/gocasters/rankr/pkg/timettl"
)

const (
	snapshotBatchSize     = 100  // Fetch 100 users at a time
	snapshotPersistBatch  = 1000 // Persist every 1000 rows
	snapshotRetryAttempts = 3
)

// EventPersistence = database layer
type EventPersistence interface {
	RecentScores(ctx context.Context, repoID int64) ([]RecentScore, error)
	AddProcessedScoreEvents(ctx context.Context, events []ProcessedScoreEvent) error
	GetVCSUserScoreBreakdown(ctx context.Context, userID string) (ScoreBreakdown, error)
	ListProcessedScoreEventsBySourceEventId(ctx context.Context, sourceEventID string) ([]ProcessedScoreEvent, error)
	IsVoided(ctx context.Context, sourceEventID string) (bool, error)
	CreateScoreEventVoid(ctx context.Context, void ScoreEventVoid) error
	UpdateRedisSyncedScoreEventVoid(ctx context.Context, sourceEventID string) error
	GetScoreEventVoid(ctx context.Context, sourceEventID string) (ScoreEventVoid, error)
	ListPendingScoreEventVoids(ctx context.Context) ([]ScoreEventVoid, error)
	AddSnapshot(ctx context.Context, snapshots []SnapshotRow) error
}

// LeaderboardCache = redis layer
type LeaderboardCache interface {
	UpsertScores(ctx context.Context, score *UpsertScore, timeframe Timeframe) error
	GetLeaderboard(ctx context.Context, leaderboard *LeaderboardQuery) (LeaderboardQueryResult, error)
	DecrementScores(ctx context.Context, processedEventID int64, score *UpsertScore) error
}

// Publisher interface for publishing processed events
type Publisher interface {
	Publish(ctx context.Context, subject string, data []byte) error
}

type Service struct {
	eventPersistence    EventPersistence
	leaderboard         LeaderboardCache
	publisher           Publisher
	processedEventTopic string
	validator           Validator
	scorer              Scorer
}

func NewService(
	persistence EventPersistence,
	leaderboard LeaderboardCache,
	publisher Publisher,
	processedEventTopic string,
	validator Validator,
	scorer Scorer,
) *Service {
	return &Service{
		eventPersistence:    persistence,
		leaderboard:         leaderboard,
		publisher:           publisher,
		processedEventTopic: processedEventTopic,
		validator:           validator,
		scorer:              scorer,
	}
}

type RecentScore struct {
	EventType string    `json:"event_type"`
	Score     int64     `json:"score"`
	Timestamp time.Time `json:"timestamp"`
}

func (s *Service) RecentScores(ctx context.Context, repoID int64) ([]RecentScore, error) {
	if repoID <= 0 {
		return nil, ErrInvalidArguments
	}
	return s.eventPersistence.RecentScores(ctx, repoID)
}

func (s *Service) ProcessScoreEvent(ctx context.Context, req *EventRequest) error {
	log := logger.L()

	if err := s.validator.ValidateEvent(req); err != nil {
		return errors.Join(ErrInvalidEventRequest, err)
	}

	isVoided, err := s.eventPersistence.IsVoided(ctx, req.ID)
	if err != nil {
		return fmt.Errorf("check void status for event %q: %w", req.ID, err)
	}
	if isVoided {
		log.Info("event is voided; skipping", slog.String("event_id", req.ID))
		return nil
	}

	awards, err := s.scorer.Score(ctx, req)
	if err != nil {
		return fmt.Errorf("score event: %w", err)
	}
	if len(awards) == 0 {
		log.Debug("event does not score; skipping", slog.String("event_id", req.ID))
		return nil
	}

	for _, award := range awards {
		if err := s.applyAward(ctx, req, award); err != nil {
			return err
		}
	}

	log.Debug(MsgSuccessfullyProcessedEvent, slog.String("event_id", req.ID))

	return nil
}

func (s *Service) applyAward(ctx context.Context, req *EventRequest, award Award) error {
	log := logger.L()

	redisKeys := make([]string, 0)
	// Update Redis leaderboard (real-time) for all timeframes
	for _, tf := range Timeframes {

		keys := s.generateKeys(strconv.FormatUint(req.RepositoryID, 10), tf, req.Timestamp)
		redisKeys = append(redisKeys, keys...)

		upsertScore := UpsertScore{
			EventID: req.ID,
			Keys:    keys,
			Score:   award.Points,
			UserID:  award.UserID,
		}
		if err := s.leaderboard.UpsertScores(ctx, &upsertScore, tf); err != nil {
			log.Error(ErrFailedToUpdateScores.Error(), slog.String("error", err.Error()))
			return errors.Join(ErrFailedToUpdateScores, err)
		}
	}

	// Publish to NATS JetStream for batch persistence (once per award)
	pse := ProcessedScoreEvent{

		UserID:        award.UserID,
		SourceEventID: req.ID,
		RepoID:        req.RepositoryID,
		EventName:     EventName(req.EventName),
		Score:         award.Points,
		RedisKeys:     redisKeys,
		Timestamp:     req.Timestamp.UTC(), // event time, so replays land in the right period

	}

	dataMsg, mErr := json.Marshal(pse)
	if mErr != nil {
		log.Error("failed to marshal processed score event", slog.String("error", mErr.Error()))
		return fmt.Errorf("marshal event: %w", mErr)
	}

	log.Info("DEBUG: Attempting to publish processed event",
		slog.String("topic", s.processedEventTopic),
		slog.String("event_id", req.ID),
		slog.Int("data_size", len(dataMsg)))
	if err := s.publisher.Publish(ctx, s.processedEventTopic, dataMsg); err != nil {
		log.Error("failed to publish processed score event", slog.String("error", err.Error()))
		return fmt.Errorf("publish event: %w", err)
	}

	return nil
}

func (s *Service) GetLeaderboard(ctx context.Context, req *GetLeaderboardRequest) (GetLeaderboardResponse, error) {
	log := logger.L()
	log.Debug(
		"GetLeaderboard request received in service layer",
		slog.Any("request", req),
	)

	if err := s.validator.ValidateGetLeaderboard(req); err != nil {
		log.Warn("Invalid leaderboard request", slog.String("error", err.Error()))
		return GetLeaderboardResponse{}, errors.Join(ErrInvalidArguments, err)
	}

	key := req.BuildKey()

	stop := int64(req.Offset) + int64(req.PageSize) - 1

	lbQuery := &LeaderboardQuery{
		Key:   key,
		Start: int64(req.Offset),
		Stop:  stop,
	}

	leaderboardScoring, err := s.leaderboard.GetLeaderboard(ctx, lbQuery)
	if err != nil {
		log.Error("Failed to get leaderboard from repository", slog.String("error", err.Error()))
		return GetLeaderboardResponse{}, err
	}

	if len(leaderboardScoring.LeaderboardRows) == 0 {
		log.Debug("No leaderboard data found for the given criteria", slog.String("key", key))
		return GetLeaderboardResponse{}, nil
	}

	leaderboardRes := mapLeaderboardScoringToParam(leaderboardScoring, req.ProjectID)
	leaderboardRes.Timeframe = req.Timeframe

	log.Debug("Successfully retrieved leaderboard data", slog.Int("row_count", len(leaderboardRes.LeaderboardRows)))
	return leaderboardRes, nil
}

// LeaderboardSnapshot creates snapshots for specified project leaderboards
func (s *Service) LeaderboardSnapshot(ctx context.Context, projectIDs []string) error {
	log := logger.L()

	log.Info("starting leaderboard snapshot creation", slog.Int("project_count", len(projectIDs)))

	keys := getSnapshotKeys(projectIDs)
	if len(keys) == 0 {
		log.Warn("no snapshot keys to process")
		return nil
	}

	// Process keys
	results := s.processKeys(ctx, keys)

	var errs []error
	for err := range results {
		if err != nil {
			errs = append(errs, err)
			log.Error("snapshot failed", slog.String("error", err.Error()))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("snapshot had %d failures: %v", len(errs), errs)
	}

	return nil
}

// processKeys processes multiple keys concurrently
func (s *Service) processKeys(ctx context.Context, keys []string) <-chan error {
	results := make(chan error, len(keys))
	var wg sync.WaitGroup

	for _, key := range keys {
		wg.Add(1)
		go func(k string) {
			defer wg.Done()

			_, err := s.createSnapshotForKey(ctx, k)
			results <- err
		}(key)
	}

	go func() {
		wg.Wait()
		close(results)
	}()
	return results
}

// createSnapshotForKey creates snapshot for a single leaderboard key
func (s *Service) createSnapshotForKey(ctx context.Context, key string) (int, error) {
	log := logger.L()
	snapshotTime := time.Now().UTC()

	var tempSnapshots []SnapshotRow
	totalRows := 0

	offset := int64(0)
	batchSize := int64(snapshotBatchSize)

	for {
		select {
		case <-ctx.Done():
			return totalRows, ctx.Err()
		default:
		}

		// Fetch batch from Redis
		query := &LeaderboardQuery{
			Key:   key,
			Start: offset,
			Stop:  offset + batchSize - 1,
		}

		leaderboard, err := s.leaderboard.GetLeaderboard(ctx, query)
		if err != nil {
			return totalRows, fmt.Errorf("failed to fetch leaderboard: %w", err)
		}

		if len(leaderboard.LeaderboardRows) == 0 {
			break
		}

		// Convert to snapshot rows
		for _, row := range leaderboard.LeaderboardRows {
			snapshot := SnapshotRow{
				Rank:              row.Rank,
				UserID:            row.UserID,
				TotalScore:        row.Score,
				LeaderboardKey:    key,
				SnapshotTimestamp: snapshotTime,
			}
			tempSnapshots = append(tempSnapshots, snapshot)
		}

		totalRows += len(leaderboard.LeaderboardRows)

		if len(tempSnapshots) >= snapshotPersistBatch {
			if err := s.persistSnapshotBatch(ctx, tempSnapshots); err != nil {
				return totalRows, fmt.Errorf("failed to persist snapshot batch: %w", err)
			}
			log.Debug("persisted snapshot batch",
				slog.String("key", key),
				slog.Int("batch_size", len(tempSnapshots)))
			tempSnapshots = tempSnapshots[:0] // Reset slice
		}

		// Next batch
		offset += batchSize

		// Safety check: prevent infinite loop
		if offset > maxOffset {
			log.Warn("offset exceeded safety limit, stopping pagination", slog.String("key", key))
			break
		}
	}

	if len(tempSnapshots) > 0 {
		if err := s.persistSnapshotBatch(ctx, tempSnapshots); err != nil {
			return totalRows, fmt.Errorf("failed to persist final snapshot batch: %w", err)
		}
	}

	return totalRows, nil
}

// persistSnapshotBatch persists a batch with retry logic
func (s *Service) persistSnapshotBatch(ctx context.Context, snapshots []SnapshotRow) error {
	log := logger.L()

	var lastErr error
	for attempt := 1; attempt <= snapshotRetryAttempts; attempt++ {
		err := s.eventPersistence.AddSnapshot(ctx, snapshots)
		if err == nil {
			return nil
		}

		lastErr = err
		log.Warn("failed persist snapshots",
			slog.String("error", lastErr.Error()))

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 2 * time.Second):
		}
	}

	return lastErr
}

// RestoreLeaderboardFromSnapshot rebuilds Redis leaderboards from the latest snapshot
func (s *Service) RestoreLeaderboardFromSnapshot(ctx context.Context, projectIDs []string) error {
	log := logger.L()

	keys := getSnapshotKeys(projectIDs)
	log.Info("starting leaderboard restore from snapshot", slog.Int("keys", len(keys)))

	// TODO: Implement restore logic
	// 1. Query latest snapshots for each key from database
	// 2. Group by leaderboard_key
	// 3. Bulk insert to Redis using pipeline
	// 4. Verify counts match

	return fmt.Errorf("not implemented")
}

// Helper: get snapshot keys for projects
func getSnapshotKeys(projectIDs []string) []string {
	keys := make([]string, 0, len(projectIDs)+1)

	// Global all-time leaderboard
	keys = append(keys, getGlobalLeaderboardKey(AllTime, ""))

	// Per-project all-time leaderboards
	for _, pID := range projectIDs {
		if pID != "" {
			keys = append(keys, getPerProjectLeaderboardKey(pID, AllTime, ""))
		}
	}

	return keys
}

// All Keys

// Global Leaderboards
// leaderboard:global:all_time	members(user_ids)
// leaderboard:global:yearly:{year}
// leaderboard:global:monthly:{year}-{month}
// leaderboard:global:weekly:{year}-W{week_number}
// leaderboard:global:daily:{year}-{month}-{day}

// Per-Project Leaderboards
// leaderboard:{project_id}:all_time
// leaderboard:{project_id}:yearly:{year}
// leaderboard:{project_id}:monthly:{year}-{month}
// leaderboard:{project_id}:weekly:{year}-W{week_number}
// leaderboard:{project_id}:daily:{year}-{month}-{day}
// generateKeys buckets by the event time at, not the processing time: a late or
// replayed event belongs to the periods it happened in.
func (s *Service) generateKeys(projectID string, timeframe Timeframe, at time.Time) []string {
	keyMap := make(map[string]struct{})
	addKey := func(key string) {
		if _, exists := keyMap[key]; !exists {
			keyMap[key] = struct{}{}
		}
	}

	var period string
	var tf Timeframe
	switch timeframe {
	case AllTime:
		addKey(getGlobalLeaderboardKey(AllTime, ""))
		addKey(getPerProjectLeaderboardKey(projectID, AllTime, ""))
	case Yearly:
		period = timettl.YearOf(at)
		tf = Yearly
	case Monthly:
		period = timettl.MonthOf(at)
		tf = Monthly
	case Weekly:
		period = timettl.WeekOf(at)
		tf = Weekly
	case Daily:
		period = timettl.DayOf(at)
		tf = Daily
	}

	if timeframe != AllTime {
		addKey(getGlobalLeaderboardKey(tf, period))
		addKey(getPerProjectLeaderboardKey(projectID, tf, period))
	}

	// Convert map keys to slice
	keys := make([]string, 0, len(keyMap))
	for k := range keyMap {
		keys = append(keys, k)
	}

	return keys
}

func calculateScore(eventType string) int64 {
	//var keys = s.keys(strconv.FormatUint(req.RepositoryID, 10))
	switch eventType {
	case PullRequestOpened.String():
		return 1
	case PullRequestClosed.String():
		return 2
	case PullRequestReview.String():
		return 3
	case IssueOpened.String():
		return 4
	case IssueClosed.String():
		return 5
	case IssueComment.String():
		return 6
	case CommitPush.String():
		return 7
	default:
		return 0
	}
}

func getGlobalLeaderboardKey(timeframe Timeframe, period string) string {
	if timeframe == AllTime {
		return fmt.Sprintf("leaderboard:global:%s", timeframe.String())
	}

	return fmt.Sprintf("leaderboard:global:%s:%s", timeframe.String(), period)
}

func getPerProjectLeaderboardKey(project string, timeframe Timeframe, period string) string {
	if timeframe == AllTime {
		return fmt.Sprintf("leaderboard:%s:%s", project, timeframe.String())
	}

	return fmt.Sprintf("leaderboard:%s:%s:%s", project, timeframe.String(), period)
}

func mapLeaderboardScoringToParam(scoring LeaderboardQueryResult, projectID *string) GetLeaderboardResponse {
	leaderboardRes := GetLeaderboardResponse{
		Timeframe:       TimeframeUnspecified.String(),
		ProjectID:       projectID,
		LeaderboardRows: make([]LeaderboardRow, 0, len(scoring.LeaderboardRows)),
	}

	for _, r := range scoring.LeaderboardRows {
		row := LeaderboardRow{
			Rank:      r.Rank,
			UserID:    r.UserID,
			Score:     r.Score,
			ProjectID: projectID,
		}

		leaderboardRes.LeaderboardRows = append(leaderboardRes.LeaderboardRows, row)
	}

	return leaderboardRes
}

func (s *Service) GetVCSUserScoreBreakdown(ctx context.Context, userID string) (GetVCSUserScoreBreakdownResponse, error) {
	log := logger.L()

	if userID == "" {
		log.Error("Invalid GetVCSUserScoreBreakdown request", slog.String("error", "user_id must not be empty"))
		return GetVCSUserScoreBreakdownResponse{}, ErrInvalidArguments
	}

	scoreBreakdown, err := s.eventPersistence.GetVCSUserScoreBreakdown(ctx, userID)
	if err != nil {
		log.Error("failed to get user score breakdown from repository", slog.Any("error", err))
		return GetVCSUserScoreBreakdownResponse{}, err
	}

	return GetVCSUserScoreBreakdownResponse(scoreBreakdown), nil
}

func (s *Service) VoidEvent(ctx context.Context, req VoidScoreEventRequest) error {
	log := logger.L()

	if err := s.validator.ValidateVoidScoreEvent(&req); err != nil {
		log.Error("Invalid void score event request", slog.String("error", err.Error()))
		return errors.Join(ErrInvalidArguments, err)
	}

	isVoided, err := s.eventPersistence.IsVoided(ctx, req.SourceEventID)
	if err != nil {
		return fmt.Errorf("check void status for event %q: %w", req.SourceEventID, err)
	}

	if isVoided {
		return ErrScoreEventAlreadyVoided
	}

	events, err := s.eventPersistence.ListProcessedScoreEventsBySourceEventId(ctx, req.SourceEventID)
	if err != nil {
		return fmt.Errorf("list processed score events for event %q: %w", req.SourceEventID, err)
	}

	if len(events) == 0 {
		return ErrScoreEventNotFound
	}

	scoreEventVoid := ScoreEventVoid{
		SourceEventID: req.SourceEventID,
		ActorID:       req.Actor,
		Reason:        req.Reason,
	}

	if err := s.eventPersistence.CreateScoreEventVoid(ctx, scoreEventVoid); err != nil {
		return err
	}

	for _, e := range events {
		decrementScore := UpsertScore{
			Keys:   e.RedisKeys,
			UserID: e.UserID,
			Score:  e.Score,
		}

		if err := s.leaderboard.DecrementScores(ctx, int64(e.ID), &decrementScore); err != nil {
			return fmt.Errorf("decrement score for event %q: %w", e.SourceEventID, err)
		}
	}

	if err := s.eventPersistence.UpdateRedisSyncedScoreEventVoid(ctx, req.SourceEventID); err != nil {
		return fmt.Errorf("mark score event void as redis synced: %w", err)
	}

	return nil
}

func (s *Service) RetryPendingVoid(ctx context.Context, sourceEventID string) error {
	events, err := s.eventPersistence.ListProcessedScoreEventsBySourceEventId(ctx, sourceEventID)
	if err != nil {
		return fmt.Errorf(
			"list processed score events for event %q: %w", sourceEventID, err)
	}

	if len(events) == 0 {
		return ErrScoreEventNotFound
	}

	for _, e := range events {
		decrementScore := UpsertScore{
			Keys:   e.RedisKeys,
			UserID: e.UserID,
			Score:  e.Score,
		}

		if err := s.leaderboard.DecrementScores(ctx, int64(e.ID), &decrementScore); err != nil {
			return fmt.Errorf(
				"decrement score for event %q: %w", sourceEventID, err)
		}
	}

	if err := s.eventPersistence.UpdateRedisSyncedScoreEventVoid(ctx, sourceEventID); err != nil {
		return fmt.Errorf("mark score event void as redis synced: %w", err)
	}

	return nil
}

func (s *Service) PendingScoreEventVoids(ctx context.Context) ([]ScoreEventVoid, error) {
	return s.eventPersistence.ListPendingScoreEventVoids(ctx)
}
