package leaderboardscoring

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/gocasters/rankr/pkg/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

type ScoringMode string

const (
	ScoringModeOff    ScoringMode = "off"
	ScoringModeShadow ScoringMode = "shadow"
	ScoringModeOn     ScoringMode = "on"
)

const (
	scoringMeterName        = "leaderboardscoring"
	shadowDifferencesMetric = "scoring.v1.shadow.differences"
	shadowErrorsMetric      = "scoring.v1.shadow.errors"
)

var ErrUnknownScoringMode = errors.New("unknown scoring.v1 mode")

type ScoringConfig struct {
	V1                 ScoringMode `koanf:"v1"`
	ExcludedAccountIDs string      `koanf:"excluded_account_ids"`
}

func NewScorer(cfg ScoringConfig, reviews ReviewStore) (Scorer, error) {
	excluded, err := parseAccountIDs(cfg.ExcludedAccountIDs)
	if err != nil {
		return nil, err
	}

	switch cfg.V1 {
	case "", ScoringModeOff:
		return NewLegacyScorer(), nil
	case ScoringModeShadow:
		return newShadowScorer(NewLegacyScorer(), NewRulesV1Scorer(reviews, excluded), otel.Meter(scoringMeterName))
	case ScoringModeOn:
		return NewRulesV1Scorer(reviews, excluded), nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownScoringMode, cfg.V1)
	}
}

func parseAccountIDs(list string) ([]uint64, error) {
	if strings.TrimSpace(list) == "" {
		return nil, nil
	}
	var ids []uint64
	for raw := range strings.SplitSeq(list, ",") {
		id, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse excluded account id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

type shadowScorer struct {
	legacy      Scorer
	v1          Scorer
	differences metric.Int64Counter
	failures    metric.Int64Counter
}

func newShadowScorer(legacy, v1 Scorer, meter metric.Meter) (Scorer, error) {
	differences, err := meter.Int64Counter(shadowDifferencesMetric)
	if err != nil {
		return nil, fmt.Errorf("create %s counter: %w", shadowDifferencesMetric, err)
	}
	failures, err := meter.Int64Counter(shadowErrorsMetric)
	if err != nil {
		return nil, fmt.Errorf("create %s counter: %w", shadowErrorsMetric, err)
	}
	return shadowScorer{legacy: legacy, v1: v1, differences: differences, failures: failures}, nil
}

func (s shadowScorer) Score(ctx context.Context, req *EventRequest) ([]Award, error) {
	awards, err := s.legacy.Score(ctx, req)
	if err != nil {
		return nil, err
	}

	v1Awards, err := s.v1.Score(ctx, req)
	if err != nil {
		s.failures.Add(ctx, 1)
		logger.L().Error("scoring v1 shadow failed", slog.String("event_id", req.ID), slog.String("error", err.Error()))
		return awards, nil
	}

	for _, d := range awardDifferences(awards, v1Awards) {
		s.differences.Add(ctx, 1)
		logger.L().Info("scoring v1 shadow difference",
			slog.String("event_id", req.ID),
			slog.String("event_name", req.EventName),
			slog.String("user_id", d.userID),
			slog.Int64("legacy", d.legacy),
			slog.Int64("v1", d.v1))
	}

	return awards, nil
}

type awardDifference struct {
	userID string
	legacy int64
	v1     int64
}

func awardDifferences(legacy, v1 []Award) []awardDifference {
	byUser := make(map[string]awardDifference, len(legacy)+len(v1))
	for _, a := range legacy {
		d := byUser[a.UserID]
		d.legacy += a.Points
		byUser[a.UserID] = d
	}
	for _, a := range v1 {
		d := byUser[a.UserID]
		d.v1 += a.Points
		byUser[a.UserID] = d
	}

	var differences []awardDifference
	for userID, d := range byUser {
		if d.legacy != d.v1 {
			d.userID = userID
			differences = append(differences, d)
		}
	}
	slices.SortFunc(differences, func(a, b awardDifference) int { return cmp.Compare(a.userID, b.userID) })
	return differences
}
