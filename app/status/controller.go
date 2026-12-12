// Package status shows traders what their rules are doing and how the engine and feed are keeping up.
package status

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// Engine supplies the user's watches and the totals shared by all users.
type Engine interface {
	Look(context.Context, string) ([]engine.RuleView, error)
	RuleCount(context.Context) (int, error)
	Speed() engine.SpeedReport
	Waiting() int
}

// Feed reports the current subscriptions and last tick.
type Feed interface {
	Status() twelvedata.Status
}

type Controller struct {
	engine Engine
	feed   Feed
	log    *slog.Logger
}

func NewController(e Engine, feed Feed, log *slog.Logger) *Controller {
	return &Controller{engine: e, feed: feed, log: log}
}

func (c *Controller) Register(router gin.IRouter) {
	router.GET("/users/:user_id/overview", web.Handle(c.log, c.overview))
	router.GET("/status", web.Handle(c.log, c.status))
}

func (c *Controller) overview(ctx *gin.Context) error {
	user, err := web.User(ctx)
	if err != nil {
		return err
	}
	rules, err := c.engine.Look(ctx.Request.Context(), user)
	if err != nil {
		return err
	}
	ctx.JSON(http.StatusOK, gin.H{"rules": describe(rules, c.feed.Status())})
	return nil
}

func (c *Controller) status(ctx *gin.Context) error {
	// Sample before the count request waits its turn behind the queued commands.
	queued := c.engine.Waiting()
	count, err := c.engine.RuleCount(ctx.Request.Context())
	if err != nil {
		return err
	}
	feed, speed := c.feed.Status(), c.engine.Speed()
	var last *time.Time
	if !feed.LastTick.IsZero() {
		last = &feed.LastTick
	}
	ctx.JSON(http.StatusOK, gin.H{
		"feed": gin.H{
			"connected": feed.Connected, "symbols": len(feed.Confirmed),
			"waiting": len(feed.Waiting), "last_tick_at": last,
		},
		"speed": gin.H{"p50_ms": speed.Half, "p99_ms": speed.Slowest, "max_ms": speed.Worst},
		"rules": count,
		"queue": queued,
	})
	return nil
}
