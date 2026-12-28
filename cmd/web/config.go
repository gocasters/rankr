package main

import (
	"fmt"
	"time"

	"github.com/gocasters/rankr/pkg/config"
	"github.com/gocasters/rankr/pkg/httpserver"
)

type Config struct {
	HTTPServer httpserver.Config `koanf:"http_server"`

	Web struct {
		ScoringPage bool  `koanf:"scoring_page"`
		Enabled     *bool `koanf:"enabled"`
		Leaderboard bool  `koanf:"leaderboard"`
	} `koanf:"web"`

	ScoringAPI struct {
		BaseURL string        `koanf:"base_url"`
		Timeout time.Duration `koanf:"timeout"`
	} `koanf:"scoring_api"`

	LeaderboardAPI struct {
		BaseURL string        `koanf:"base_url"`
		Timeout time.Duration `koanf:"timeout"`
	} `koanf:"leaderboard_api"`
}

func loadConfig(configPath string) (Config, error) {

	var cfg Config

	err := config.Load(config.Options{
		Prefix:       "WEB",
		Delimiter:    ".",
		Separator:    "__",
		YamlFilePath: configPath,
	}, &cfg)

	if err != nil {
		return Config{}, fmt.Errorf("web: load config: %w", err)
	}

	return cfg, nil
}
