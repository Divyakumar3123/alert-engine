// Package web holds what every HTTP controller shares: the order of middleware and the shape of errors.
package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Error is an answer other than success. The client sees {"error": "..."} with the reason.
type Error struct {
	Status int
	Reason string
}

func (e *Error) Error() string { return e.Reason }

// Invalid is a 400 that says what to fix.
func Invalid(format string, args ...any) error {
	return &Error{Status: http.StatusBadRequest, Reason: fmt.Sprintf(format, args...)}
}

// NotFound is a 404 that says what does not exist.
func NotFound(format string, args ...any) error {
	return &Error{Status: http.StatusNotFound, Reason: fmt.Sprintf(format, args...)}
}

// Handler is an HTTP handler that returns its error instead of writing it.
type Handler func(c *gin.Context) error

// Handle turns a Handler into gin's form and answers its error. A package can give its errors a status by returning an
// Error; anything unknown is logged in full and answered as a 500 without details.
func Handle(log *slog.Logger, handler Handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		err := handler(c)
		if err == nil {
			return
		}
		var known *Error
		switch {
		case errors.As(err, &known):
			Fail(c, known.Status, known.Reason)
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			Fail(c, http.StatusServiceUnavailable, "the engine is busy, try again")
		default:
			log.Error("request failed", "method", c.Request.Method, "path", c.Request.URL.Path, "error", err)
			Fail(c, http.StatusInternalServerError, "internal error")
		}
	}
}

// Fail answers with an error and stops the chain.
func Fail(c *gin.Context, status int, reason string) {
	c.AbortWithStatusJSON(status, gin.H{"error": reason})
}

// User reads the user from the path.
func User(c *gin.Context) (string, error) {
	const limit = 200
	user := c.Param("user_id")
	if user == "" || len(user) > limit || strings.ContainsRune(user, 0) {
		return "", Invalid("user_id: must be 1 to %d bytes long", limit)
	}
	return user, nil
}

// Body reads a request's body, up to a size no honest request reaches.
func Body(c *gin.Context) ([]byte, error) {
	const limit = 1 << 20
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err != nil {
		return nil, Invalid("body: cannot be read: %s", err)
	}
	return body, nil
}

// NewRouter builds the router with its middleware, outermost first.
func NewRouter(log *slog.Logger) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.UseEscapedPath = true      // a user_id may contain an encoded slash
	router.UnescapePathValues = false // decodeParams does it
	router.HandleMethodNotAllowed = true
	router.Use(recovery(log), logRequests(log), decodeParams)
	router.NoRoute(func(c *gin.Context) {
		Fail(c, http.StatusNotFound, fmt.Sprintf("%s %s does not exist; the API is described in /openapi.json", c.Request.Method, c.Request.URL.Path))
	})
	router.NoMethod(func(c *gin.Context) {
		Fail(c, http.StatusMethodNotAllowed, fmt.Sprintf("%s is not allowed on %s; the API is described in /openapi.json", c.Request.Method, c.Request.URL.Path))
	})
	return router
}

// decodeParams decodes the values in the path. Gin would read them like a query, where + means a space.
func decodeParams(c *gin.Context) {
	for i, param := range c.Params {
		value, err := url.PathUnescape(param.Value)
		if err != nil {
			Fail(c, http.StatusBadRequest, fmt.Sprintf("%s: %s", param.Key, err))
			return
		}
		c.Params[i].Value = value
	}
}

func recovery(log *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, reason any) {
		log.Error("request panicked", "method", c.Request.Method, "path", c.Request.URL.Path, "reason", reason)
		Fail(c, http.StatusInternalServerError, "internal error")
	})
}

// logRequests logs slow and failed requests. Logging every request would cost more than the request itself under load.
func logRequests(log *slog.Logger) gin.HandlerFunc {
	const slow = time.Second
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		status, took := c.Writer.Status(), time.Since(started)
		if status >= http.StatusInternalServerError || took > slow {
			log.Warn("request", "method", c.Request.Method, "path", c.Request.URL.Path, "status", status, "ms", took.Milliseconds())
		}
	}
}
