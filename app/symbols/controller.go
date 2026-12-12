// Package symbols finds instruments by ticker or name for the rule editor.
package symbols

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Divyakumar3123/alert-engine/platform/web"
)

type Controller struct {
	service *Service
	log     *slog.Logger
}

func NewController(service *Service, log *slog.Logger) *Controller {
	return &Controller{service: service, log: log}
}

func (c *Controller) Register(router gin.IRouter) {
	router.GET("/symbols", web.Handle(c.log, c.search))
}

func (c *Controller) search(ctx *gin.Context) error {
	matches, err := c.service.Search(ctx.Request.Context(), ctx.Query("q"))
	if err != nil {
		return &web.Error{Status: http.StatusServiceUnavailable, Reason: "symbol_search: " + err.Error()}
	}
	ctx.JSON(http.StatusOK, gin.H{"symbols": matches})
	return nil
}
