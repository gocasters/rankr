package leaderboardscoring

// PublicRules contains only displayable parameters, never excluded account IDs.
type PublicRules struct {
	Version        string `json:"version"`
	Rules          []Rule `json:"rules"`
	DailyReviewCap int    `json:"daily_review_cap,omitempty"`
}

type Rule struct {
	Event  string `json:"event"`
	Points int64  `json:"points"`
}

// ActiveRules uses the engine installed in this process, including its actual
// weights. An unknown engine must not silently advertise the legacy formula.
func (s *Service) ActiveRules() (PublicRules, bool) {
	switch s.scorer.(type) {
	case legacyScorer:
		out := PublicRules{Version: "legacy"}
		for _, event := range []EventName{PullRequestOpened, PullRequestClosed, PullRequestReview, IssueOpened, IssueClosed, IssueComment, CommitPush} {
			out.Rules = append(out.Rules, Rule{event.String(), calculateScore(event.String())})
		}
		return out, true
	case rulesV1Scorer:
		return PublicRules{Version: "v1", DailyReviewCap: dailyReviewCap, Rules: []Rule{
			{"merged_pull_request", mergedPullRequestPoints},
			{"merged_review", reviewPoints},
		}}, true
	default:
		return PublicRules{}, false
	}
}
