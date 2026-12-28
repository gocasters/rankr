package leaderboardscoring

import (
	validation "github.com/go-ozzo/ozzo-validation/v4"
	types "github.com/gocasters/rankr/type"
	"time"
)

type EventName string

const (
	PullRequestOpened EventName = "pull_request_opened"
	PullRequestClosed EventName = "pull_request_closed"
	PullRequestReview EventName = "pull_request_review"

	IssueOpened  EventName = "issue_opened"
	IssueClosed  EventName = "issue_closed"
	IssueComment EventName = "issue_comment"

	CommitPush EventName = "commit_push"
)

func (e EventName) Validate() error {
	return validation.Validate(string(e),
		validation.Required,
		validation.In(
			string(PullRequestOpened),
			string(PullRequestClosed),
			string(PullRequestReview),
			string(IssueOpened),
			string(IssueClosed),
			string(IssueComment),
			string(CommitPush),
		),
	)
}

func (e EventName) String() string {
	switch e {
	case PullRequestOpened:
		return "pull_request_opened"
	case PullRequestClosed:
		return "pull_request_closed"
	case PullRequestReview:
		return "pull_request_review"
	case IssueOpened:
		return "issue_opened"
	case IssueClosed:
		return "issue_closed"
	case IssueComment:
		return "issue_comment"
	case CommitPush:
		return "commit_push"
	default:
		return "unknown"
	}
}

type Event struct {
	ID             string
	EventName      EventName
	RepositoryID   uint64
	RepositoryName string
	ContributorID  int
	Score          int64
	Timestamp      time.Time // UTC
}

type Timeframe int

const (
	TimeframeUnspecified Timeframe = iota
	AllTime
	Yearly
	Monthly
	Weekly
	Daily
)

var Timeframes = []Timeframe{
	AllTime,
	Yearly,
	Monthly,
	Weekly,
	Daily,
}

func (tf Timeframe) String() string {
	switch tf {
	case AllTime:
		return "all_time"
	case Yearly:
		return "yearly"
	case Monthly:
		return "monthly"
	case Weekly:
		return "weekly"
	case Daily:
		return "daily"
	default:
		return "unknown"
	}
}

type UpsertScore struct {
	EventID string
	Keys    []string
	Score   int64
	UserID  string
}

type LeaderboardQuery struct {
	Key   string
	Start int64
	Stop  int64
}

type LeaderboardEntry struct {
	Rank   int64
	UserID string
	Score  int64
}

type LeaderboardQueryResult struct {
	LeaderboardRows []LeaderboardEntry
}

type ProcessedScoreEvent struct {
	ID            uint64    `json:"id"`
	SourceEventID string    `json:"source_event_id"`
	UserID        string    `json:"user_id"`
	RepoID        uint64    `json:"repo_id"`
	Score         int64     `json:"score"`
	EventName     EventName `json:"event_name"`
	RedisKeys     []string  `json:"redis_keys"`
	Timestamp     time.Time `json:"timestamp"`
}

type SnapshotRow struct {
	ID                int64
	Rank              int64
	UserID            string
	TotalScore        int64
	LeaderboardKey    string
	SnapshotTimestamp time.Time
}

const (
	minPageSize = 1
	maxPageSize = 1_000
	minOffset   = 0
	maxOffset   = 1_000_000
)

type ScoreBreakdown struct {
	PR     int64
	Review int64
	Issue  int64
}

type ScoreEventVoid struct {
	SourceEventID string
	ActorID       types.ID
	Reason        string
	RedisSynced   bool
}
