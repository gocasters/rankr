package main

import (
	"embed"
	"fmt"
	"net/http"

	"github.com/gocasters/rankr/pkg/httpserver"
	"github.com/labstack/echo/v4"
)

//go:embed fonts/vazirmatn-33.003.woff2 fonts/OFL.txt
var webFonts embed.FS

func newServer(cfg httpserver.Config) (*httpserver.Server, error) {
	const fontPath = "/assets/vazirmatn-33.003.woff2"
	const licensePath = "/assets/vazirmatn-OFL.txt"
	cfg.PublicPaths = append(cfg.PublicPaths, fontPath, licensePath)
	server, err := httpserver.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("web: create server: %w", err)
	}

	router := server.GetRouter()
	router.FileFS(licensePath, "fonts/OFL.txt", webFonts)

	font, err := webFonts.ReadFile("fonts/vazirmatn-33.003.woff2")
	if err != nil {
		return nil, fmt.Errorf("web: read embedded font: %w", err)
	}
	router.GET(fontPath, func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return c.Blob(http.StatusOK, "font/woff2", font)
	})

	router.GET("/v1/health-check", func(c echo.Context) error {
		return c.JSON(http.StatusOK, echo.Map{
			"status": "ok",
		})
	})

	return server, nil
}
