package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gocasters/rankr/adapter/leaderboardstat"
	"github.com/gocasters/rankr/pkg/httpserver"
	"github.com/gocasters/rankr/pkg/path"
	"github.com/spf13/cobra"
)

func newRootCommand(startServer func(context.Context, *httpserver.Server) error) *cobra.Command {
	root := &cobra.Command{
		Use: "web",
	}

	preview := root.PersistentFlags().Bool(
		"preview", false, "Enable a local preview with sample data",
	)
	leaderboard := root.PersistentFlags().Bool(
		"leaderboard", false, "Enable the API-backed leaderboard page",
	)

	root.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "Start the web service",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			configPath := os.Getenv("CONFIG_PATH")

			if configPath == "" {
				projectRoot, err := path.PathProjectRoot()
				if err != nil {
					return fmt.Errorf("web: find project root: %w", err)
				}

				configPath = filepath.Join(
					projectRoot, "deploy", "web", "development", "config.yml",
				)
			}

			cfg, err := loadConfig(configPath)
			if err != nil {
				return err
			}

			// The CLI switches still opt into local use when web.enabled is unset.
			webEnabled := *preview || *leaderboard
			if cfg.Web.Enabled != nil {
				webEnabled = *cfg.Web.Enabled
			}
			if !webEnabled {
				return nil
			}

			leaderboardEnabled := cfg.Web.Leaderboard
			if cmd.Flags().Changed("leaderboard") {
				leaderboardEnabled = *leaderboard
			}

			if cfg.Web.ScoringPage {
				cfg.HTTPServer.PublicPaths = append(cfg.HTTPServer.PublicPaths, scoringPath)
			}
			if *preview {
				cfg.HTTPServer.PublicPaths = append(
					cfg.HTTPServer.PublicPaths, "/preview",
				)
			}

			var client *leaderboardstat.HTTPClient
			if leaderboardEnabled {
				client, err = leaderboardstat.NewHTTPClient(
					cfg.LeaderboardAPI.BaseURL,
					cfg.LeaderboardAPI.Timeout,
				)
				if err != nil {
					return fmt.Errorf("web: create leaderboard client: %w", err)
				}

				cfg.HTTPServer.PublicPaths = append(
					cfg.HTTPServer.PublicPaths, "/leaderboard",
				)
			}

			server, err := newServer(cfg.HTTPServer)
			if err != nil {
				return err
			}

			if cfg.Web.ScoringPage {
				if err := registerScoring(server.GetRouter(), cfg); err != nil {
					return err
				}
			}
			registerLeaderboardPreview(server.GetRouter(), *preview)
			registerLeaderboard(
				server.GetRouter(), client, leaderboardEnabled,
			)

			return startServer(cmd.Context(), server)
		},
	})

	return root
}
