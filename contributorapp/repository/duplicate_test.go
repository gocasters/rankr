package repository

import (
	"errors"
	"testing"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestMapDuplicate(t *testing.T) {
	require.ErrorIs(t, mapDuplicate(&pgconn.PgError{Code: "23505"}), contributor.ErrContributorExists)

	other := errors.New("connection lost")
	require.Equal(t, other, mapDuplicate(other))
}
