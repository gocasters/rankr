package role

import (
	"github.com/labstack/echo/v4"
	"net/http"
)

// Role represents a user role value.
type Role string

const (
	Admin Role = "admin"
	User  Role = "user"
)

func Parse(value string) (Role, bool) {
	switch Role(value) {
	case Admin, User:
		return Role(value), true
	default:
		return "", false
	}
}

func RequireAdmin(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		userRole := c.Request().Header.Get("X-Role")

		role, exists := Parse(userRole)
		if !exists {
			return echo.NewHTTPError(http.StatusForbidden, "admin access required")
		}

		if role != Admin {
			return echo.NewHTTPError(
				http.StatusForbidden,
				"admin access required",
			)
		}

		return next(c)
	}
}
