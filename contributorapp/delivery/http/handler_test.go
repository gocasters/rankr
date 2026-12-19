package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/cachemanager"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

type takenRepo struct{ contributor.Repository }

func (takenRepo) CreateContributor(context.Context, contributor.Contributor) (*contributor.Contributor, error) {
	return nil, contributor.ErrContributorExists
}

func TestCreateContributor_ExistingAccountIsConflict(t *testing.T) {
	h := Handler{ContributorService: contributor.NewService(takenRepo{}, cachemanager.CacheManager{}, contributor.NewValidator())}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"github_id":5,"github_username":"octocat","password":"secret123","privacy_mode":"real"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	require.NoError(t, h.createContributor(echo.New().NewContext(req, rec)))
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
}
