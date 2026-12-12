package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func checkError(t *testing.T, router http.Handler, method, path string, status int, reason string) {
	t.Helper()
	answer := httptest.NewRecorder()
	router.ServeHTTP(answer, httptest.NewRequest(method, path, nil))
	var body map[string]string
	if answer.Code != status || !strings.HasPrefix(answer.Header().Get("Content-Type"), "application/json") ||
		json.Unmarshal(answer.Body.Bytes(), &body) != nil || len(body) != 1 || body["error"] != reason {
		t.Errorf("%s %s got %d %s, want %d with only error %q", method, path, answer.Code, answer.Body, status, reason)
	}
}

func TestHandlerErrors(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for _, tc := range []struct {
		name   string
		err    error
		status int
		reason string
	}{
		{"invalid", Invalid("bad %s", "interval"), 400, "bad interval"},
		{"missing", fmt.Errorf("lookup: %w", NotFound("no rule %d", 7)), 404, "no rule 7"},
		{"cancelled", context.Canceled, 503, "the engine is busy, try again"},
		{"timeout", fmt.Errorf("read: %w", context.DeadlineExceeded), 503, "the engine is busy, try again"},
		{"unexpected", errors.New("private database details"), 500, "internal error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := NewRouter(log)
			router.GET("/test", Handle(log, func(*gin.Context) error { return tc.err }))
			checkError(t, router, "GET", "/test", tc.status, tc.reason)
		})
	}
}

func TestPanicHidesDetails(t *testing.T) {
	router := NewRouter(slog.New(slog.DiscardHandler))
	router.GET("/panic", func(*gin.Context) { panic("private details") })
	checkError(t, router, "GET", "/panic", 500, "internal error")
}

func TestRouteErrorsPointToDescription(t *testing.T) {
	router := NewRouter(slog.New(slog.DiscardHandler))
	router.GET("/known", func(*gin.Context) {})
	checkError(t, router, "GET", "/missing", 404, "GET /missing does not exist; the API is described in /openapi.json")
	checkError(t, router, "POST", "/known", 405, "POST is not allowed on /known; the API is described in /openapi.json")
}

func userRouter() http.Handler {
	log := slog.New(slog.DiscardHandler)
	router := NewRouter(log)
	router.GET("/users/:user_id/alerts", Handle(log, func(c *gin.Context) error {
		user, err := User(c)
		if err == nil {
			c.String(http.StatusOK, "%s", user)
		}
		return err
	}))
	return router
}

func checkUser(t *testing.T, router http.Handler, path, want string) {
	t.Helper()
	answer := httptest.NewRecorder()
	router.ServeHTTP(answer, httptest.NewRequest("GET", "/users/"+path+"/alerts", nil))
	if answer.Code != http.StatusOK || answer.Body.String() != want {
		t.Errorf("%q got %d %q, want 200 %q", path, answer.Code, answer.Body.String(), want)
	}
}

func TestUserPathDecodesOnce(t *testing.T) {
	router := userRouter()
	for _, tc := range []struct{ path, want string }{
		{"a%20b", "a b"},
		{"a%2Fb", "a/b"},
		{"a+b", "a+b"},
		{"a%2Bb", "a+b"},
		{"a%252Fb", "a%2Fb"},
		{"%E6%9D%8E", "李"},
		{"दिव्या", "दिव्या"},
		{"a%20b%2Fc", "a b/c"},
		{"a%2Bb%2Fc", "a+b/c"},
		{"a+b%2Fc", "a+b/c"},
		{"a%2520b", "a%20b"},
	} {
		checkUser(t, router, tc.path, tc.want)
	}
	for _, bad := range []string{"a%00b", strings.Repeat("x", 201)} {
		checkError(t, router, "GET", "/users/"+bad+"/alerts", 400, "user_id: must be 1 to 200 bytes long")
	}
}

func TestRuleAndFilePathsDecodeOnce(t *testing.T) {
	router := NewRouter(slog.New(slog.DiscardHandler))
	router.GET("/users/:user_id/rules/:rule_id/backtest", func(c *gin.Context) {
		c.String(200, "%s", c.Param("rule_id"))
	})
	router.GET("/static/*file", func(c *gin.Context) {
		c.String(200, "%s", c.Param("file"))
	})
	for path, want := range map[string]string{
		"/users/a+b%2Fc/rules/a+b%2Fc/backtest": "a+b/c",
		"/users/a/rules/r%252F1/backtest":       "r%2F1",
		"/static/a+b%20c%2520.js":               "/a+b c%20.js",
	} {
		answer := httptest.NewRecorder()
		router.ServeHTTP(answer, httptest.NewRequest("GET", path, nil))
		if answer.Code != 200 || answer.Body.String() != want {
			t.Errorf("%q got %d %q, want 200 %q", path, answer.Code, answer.Body.String(), want)
		}
	}
}
