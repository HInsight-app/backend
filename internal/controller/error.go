package controller

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/labstack/echo/v4"
)

const (
	errInvalidPayload  = "Invalid request payload"
	errUserContextLost = "User context lost"
)

func errorResponse(c echo.Context, status int, msg string) error {
	return c.JSON(status, map[string]string{"error": msg})
}

// internalError logs the real error server-side and sends the client a
// generic message, so database details never reach users.
func internalError(c echo.Context, err error) error {
	logServerError(c, err)
	return errorResponse(c, http.StatusInternalServerError, "internal server error")
}

// unavailableError is used where a DB failure must not look like an auth
// failure: the client keeps its session and retries later.
func unavailableError(c echo.Context, err error) error {
	logServerError(c, err)
	return errorResponse(c, http.StatusServiceUnavailable, "service unavailable")
}

// logServerError skips requests the client cancelled (e.g. it navigated
// away): those are not server failures and would drown out real alerts.
func logServerError(c echo.Context, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	log.Printf("%s %s: %v", c.Request().Method, c.Path(), err)
}
