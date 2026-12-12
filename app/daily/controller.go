package daily

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Divyakumar3123/alert-engine/app/rule"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// Rules finds a saved rule.
type Rules interface {
	Get(user, id string) (*rule.Rule, error)
}

// Controller answers backtests.
type Controller struct {
	service *Service
	rules   Rules
	log     *slog.Logger
}

// NewController makes the controller.
func NewController(service *Service, rules Rules, log *slog.Logger) *Controller {
	return &Controller{service: service, rules: rules, log: log}
}

// Register adds the routes.
func (c *Controller) Register(router gin.IRouter) {
	router.GET("/users/:user_id/rules/:rule_id/backtest", web.Handle(c.log, c.saved))
	router.POST("/users/:user_id/backtest", web.Handle(c.log, c.draft))
}

// saved runs a rule that exists.
func (c *Controller) saved(ctx *gin.Context) error {
	user, err := web.User(ctx)
	if err != nil {
		return err
	}
	id := ctx.Param("rule_id")
	r, err := c.rules.Get(user, id)
	if errors.Is(err, rule.ErrNotFound) {
		return web.NotFound("rule %q does not exist for this user", id)
	}
	if err != nil {
		return err
	}
	return c.answer(ctx, r)
}

// draft runs a rule that is not saved, so a trader can look before making it.
func (c *Controller) draft(ctx *gin.Context) error {
	user, err := web.User(ctx)
	if err != nil {
		return err
	}
	body, err := web.Body(ctx)
	if err != nil {
		return err
	}
	r, err := rule.New(user, body, time.Now())
	if err != nil {
		return refuse(err)
	}
	return c.answer(ctx, r)
}

func (c *Controller) answer(ctx *gin.Context, r *rule.Rule) error {
	days := 30
	if text, given := ctx.GetQuery("days"); given {
		var err error
		if days, err = strconv.Atoi(text); err != nil || days < 1 || days > MaxDays {
			return web.Invalid("days: must be a whole number from 1 to %d, got %q", MaxDays, text)
		}
	}
	result, err := c.service.Backtest(ctx.Request.Context(), r, days)
	if err != nil {
		return refuse(err)
	}
	ctx.JSON(http.StatusOK, result)
	return nil
}

// refuse gives an error the status that tells the caller what to do: fix the rule, or try again.
func refuse(err error) error {
	var invalid *rule.InvalidError
	var unknown *UnknownError
	switch {
	case errors.As(err, &invalid):
		return web.Invalid("%s", invalid)
	case errors.As(err, &unknown):
		return &web.Error{Status: http.StatusServiceUnavailable, Reason: unknown.Error()}
	}
	return err
}
