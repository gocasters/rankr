package http

import (
	"github.com/gocasters/rankr/pkg/httpserver"
	"github.com/gocasters/rankr/pkg/role"
)

type Server struct {
	HTTPServer *httpserver.Server
	Handler    Handler
}

func New(server *httpserver.Server, handler Handler) Server {
	return Server{
		HTTPServer: server,
		Handler:    handler,
	}
}

func (s Server) Serve() error {
	s.RegisterRoutes()
	if err := s.HTTPServer.Start(); err != nil {
		return err
	}

	return nil
}

func (s Server) RegisterRoutes() {
	router := s.HTTPServer.GetRouter()

	v1 := router.Group("/v1")
	v1.GET("/scoring/rules", s.Handler.activeRules)
	v1.GET("/health-check", s.healthCheck)
	if s.Handler.Projects != nil && len(s.Handler.PublicScoreRepos) > 0 {
		v1.GET("/projects/:id/recent-scores", s.Handler.recentScores)
	}

	v1.POST("/score-events/:source_event_id/void", s.Handler.voidScoreEvent, role.RequireAdmin)
}
