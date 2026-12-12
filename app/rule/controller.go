package rule

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// Controller answers the requests under /users/{user_id}/rules.
type Controller struct {
	service *Service
	log     *slog.Logger
}

// NewController makes the controller.
func NewController(service *Service, log *slog.Logger) *Controller {
	return &Controller{service: service, log: log}
}

// Register adds the routes.
func (c *Controller) Register(router gin.IRouter) {
	router.POST("/users/:user_id/rules", web.Handle(c.log, c.create))
	router.GET("/users/:user_id/rules", web.Handle(c.log, c.list))
	router.DELETE("/users/:user_id/rules/:rule_id", web.Handle(c.log, c.delete))
}

// view is a rule as the API shows it.
type view struct {
	ID        string          `json:"rule_id"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
	Kind      Kind            `json:"kind"`
	Text      string          `json:"text"` // the condition in words
	Created   time.Time       `json:"created_at"`
}

func show(r *Rule) view {
	return view{ID: r.ID, Name: r.Name, Symbols: r.Symbols, Condition: r.Condition, Kind: r.Kind, Text: r.Tree.String(), Created: r.Created}
}

func (c *Controller) create(ctx *gin.Context) error {
	user, err := web.User(ctx)
	if err != nil {
		return err
	}
	body, err := web.Body(ctx)
	if err != nil {
		return err
	}
	r, err := c.service.Create(ctx.Request.Context(), user, body)
	var invalid *InvalidError
	if errors.As(err, &invalid) {
		return web.Invalid("%s", invalid)
	}
	if err != nil {
		return err
	}
	ctx.JSON(http.StatusCreated, show(r))
	return nil
}

func (c *Controller) list(ctx *gin.Context) error {
	user, err := web.User(ctx)
	if err != nil {
		return err
	}
	rules, err := c.service.List(user)
	if err != nil {
		return err
	}
	views := make([]view, len(rules))
	for i, r := range rules {
		views[i] = show(r)
	}
	ctx.JSON(http.StatusOK, gin.H{"rules": views})
	return nil
}

func (c *Controller) delete(ctx *gin.Context) error {
	user, err := web.User(ctx)
	if err != nil {
		return err
	}
	id := ctx.Param("rule_id")
	err = c.service.Delete(ctx.Request.Context(), user, id)
	if errors.Is(err, ErrNotFound) {
		return web.NotFound("rule %q does not exist for this user", id)
	}
	if err != nil {
		return err
	}
	ctx.Status(http.StatusNoContent)
	return nil
}
