package alert

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// Controller answers GET /users/{user_id}/alerts.
type Controller struct {
	alerts *Repository
	log    *slog.Logger
}

// NewController makes the controller.
func NewController(alerts *Repository, log *slog.Logger) *Controller {
	return &Controller{alerts: alerts, log: log}
}

// Register adds the routes.
func (c *Controller) Register(router gin.IRouter) {
	router.GET("/users/:user_id/alerts", web.Handle(c.log, c.list))
}

func (c *Controller) list(ctx *gin.Context) error {
	user, err := web.User(ctx)
	if err != nil {
		return err
	}
	since, err := parseSince(ctx.Query("since"))
	if err != nil {
		return err
	}
	alerts, err := c.alerts.Since(user, since)
	if err != nil {
		return err
	}
	ctx.JSON(http.StatusOK, gin.H{"alerts": alerts})
	return nil
}

func parseSince(text string) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil // all of them
	}
	// A "+00:00" that was not encoded arrives as " 00:00".
	since, err := time.Parse(time.RFC3339, strings.Replace(text, " ", "+", 1))
	if err != nil {
		return time.Time{}, web.Invalid("since: %q is not a time; write it like 2026-12-12T15:00:00Z", text)
	}
	return since, nil
}
