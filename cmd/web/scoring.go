package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
)

const scoringPath = "/scoring"

//go:embed templates/scoring.html
var scoringHTML string

type scoringPage struct {
	Version        string `json:"version"`
	DailyReviewCap int64  `json:"daily_review_cap"`
	Rules          []struct {
		Event  string `json:"event"`
		Points *int64 `json:"points"`
	} `json:"rules"`
}

func fetchRules(ctx context.Context, client *http.Client, endpoint string) (scoringPage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return scoringPage{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return scoringPage{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return scoringPage{}, fmt.Errorf("scoring API returned %d", res.StatusCode)
	}
	var page scoringPage
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&page); err != nil {
		return scoringPage{}, err
	}
	if len(page.Rules) == 0 || (page.Version != "legacy" && page.Version != "v1") || (page.Version == "v1" && page.DailyReviewCap < 1) {
		return scoringPage{}, fmt.Errorf("invalid scoring version or rules")
	}
	for _, rule := range page.Rules {
		if rule.Points == nil || rule.Event == "" {
			return scoringPage{}, fmt.Errorf("incomplete scoring rule")
		}
	}
	return page, nil
}

func registerScoring(router *echo.Echo, cfg Config) error {
	base, err := url.Parse(cfg.ScoringAPI.BaseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || cfg.ScoringAPI.Timeout <= 0 {
		return fmt.Errorf("web: scoring_api requires an absolute HTTP(S) URL and positive timeout")
	}
	labels := map[string]string{
		"pull_request_opened": "ایجاد پول\u200cریکوئست", "pull_request_closed": "بستن پول\u200cریکوئست",
		"pull_request_review": "بررسی پول\u200cریکوئست", "issue_opened": "ثبت ایشو",
		"issue_closed": "بستن ایشو", "issue_comment": "نظر روی ایشو", "commit_push": "ارسال کامیت",
		"merged_pull_request": "پول\u200cریکوئست ادغام\u200cشده", "merged_review": "بررسی پول\u200cریکوئست ادغام\u200cشده",
	}
	funcs := template.FuncMap{
		"event": func(key string) string {
			if label := labels[key]; label != "" {
				return label
			}
			return key
		},
		"digits": func(n int64) string {
			return strings.Map(func(r rune) rune {
				if r >= '0' && r <= '9' {
					return r - '0' + '۰'
				}
				return r
			}, strconv.FormatInt(n, 10))
		},
	}
	tmpl, err := template.New("scoring").Funcs(funcs).Parse(scoringHTML)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: cfg.ScoringAPI.Timeout}
	endpoint := base.JoinPath("v1", "scoring", "rules").String()
	router.GET(scoringPath, func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		status := http.StatusOK
		page, err := fetchRules(c.Request().Context(), client, endpoint)
		if err != nil {
			c.Logger().Error(err)
			status = http.StatusBadGateway
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, page); err != nil {
			return err
		}
		return c.HTMLBlob(status, buf.Bytes())
	})
	return nil
}
