package http

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gocasters/rankr/adapter/project"
	"github.com/gocasters/rankr/leaderboardscoringapp/service/leaderboardscoring"
	types "github.com/gocasters/rankr/type"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

type LeaderboardScoring interface {
	RecentScores(ctx context.Context, repoID int64) ([]leaderboardscoring.RecentScore, error)
	VoidEvent(ctx context.Context, req leaderboardscoring.VoidScoreEventRequest) error
	ActiveRules() (leaderboardscoring.PublicRules, bool)
}

type Handler struct {
	PublicScoreRepos map[string]int64
	Projects         *project.HTTPClient
	LeaderboardSVC   LeaderboardScoring
}

func NewHandler(leaderboardSVC LeaderboardScoring) Handler {
	return Handler{LeaderboardSVC: leaderboardSVC}
}

func (h Handler) recentScores(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil || id == uuid.Nil {
		return echo.ErrBadRequest
	}
	// Project links are user-managed. Only publish explicitly approved score histories.
	approvedID, ok := h.PublicScoreRepos[id.String()]
	if !ok || approvedID <= 0 {
		return echo.ErrNotFound
	}
	ctx := c.Request().Context()
	// Resolve visibility here too: callers can reach this route without cmd/web.
	repo, found, err := h.Projects.GetPublicProject(ctx, id)
	if err != nil {
		return echo.ErrBadGateway.WithInternal(err)
	}
	if !found {
		return echo.ErrNotFound
	}
	repoID, err := strconv.ParseInt(repo.RepositoryID, 10, 64)
	if err != nil || repoID <= 0 || strconv.FormatInt(repoID, 10) != repo.RepositoryID {
		return echo.ErrBadGateway
	}
	if repo.Provider != "GITHUB" || repoID != approvedID {
		return echo.ErrNotFound
	}
	events, err := h.LeaderboardSVC.RecentScores(ctx, repoID)
	if err != nil {
		return echo.ErrInternalServerError.WithInternal(err)
	}
	return c.JSON(http.StatusOK, echo.Map{"repository_id": repo.RepositoryID, "events": events})
}

func (h Handler) HealthCheck(c echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

func (h Handler) activeRules(c echo.Context) error {
	rules, ok := h.LeaderboardSVC.ActiveRules()
	if !ok {
		return echo.ErrServiceUnavailable
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, rules)
}

type voidScoreEventRequest struct {
	Reason string `json:"reason"`
}

func (h Handler) voidScoreEvent(c echo.Context) error {
	var input voidScoreEventRequest
	if err := c.Bind(&input); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid input"})
	}

	actorID, err := strconv.ParseUint(c.Request().Header.Get("X-USER-ID"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid user id"})
	}

	err = h.LeaderboardSVC.VoidEvent(c.Request().Context(), leaderboardscoring.VoidScoreEventRequest{
		SourceEventID: c.Param("source_event_id"),
		Actor:         types.ID(actorID),
		Reason:        input.Reason,
	})

	if err != nil {
		code, msg := statusErrorCode(err)
		return c.JSON(code, echo.Map{"error": msg})
	}

	return c.NoContent(http.StatusNoContent)
}

func statusErrorCode(err error) (int, string) {
	switch {
	case errors.Is(err, leaderboardscoring.ErrInvalidArguments):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, leaderboardscoring.ErrScoreEventNotFound):
		return http.StatusNotFound, err.Error()

	case errors.Is(err, leaderboardscoring.ErrScoreEventAlreadyVoided):
		return http.StatusConflict, err.Error()

	default:
		return http.StatusInternalServerError, "internal server error"
	}
}
