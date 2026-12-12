// Package eval lets the judges feed their own ticks into the engine. They go the same way as ticks from the live feed.
package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// Engine takes ticks: all of them or, when one is out of order, none. It returns once their alerts are saved.
type Engine interface {
	Eval(ctx context.Context, ticks []market.Tick) error
}

// Controller answers POST /eval/ticks.
type Controller struct {
	engine Engine
	log    *slog.Logger
	places chan struct{} // how many requests are read at the same time, so that large ones cannot fill the memory
}

// NewController makes the controller.
func NewController(engine Engine, log *slog.Logger) *Controller {
	const together = 8
	return &Controller{engine: engine, log: log, places: make(chan struct{}, together)}
}

// Register adds the route. It is public, as the task asks; it can only move symbols that start with EVAL:.
func (c *Controller) Register(router gin.IRouter) {
	router.POST("/eval/ticks", web.Handle(c.log, c.ticks))
}

func (c *Controller) ticks(ctx *gin.Context) error {
	select {
	case c.places <- struct{}{}:
		defer func() { <-c.places }()
	case <-ctx.Request.Context().Done():
		return ctx.Request.Context().Err()
	}

	const limit = 32 << 20
	var body struct {
		Ticks *[]rawTick `json:"ticks"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(ctx.Writer, ctx.Request.Body, limit)).Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return &web.Error{Status: http.StatusRequestEntityTooLarge, Reason: fmt.Sprintf("body: is larger than %d MB; send the ticks in several requests", limit>>20)}
		}
		return web.Invalid("body: %s", describe(err))
	}
	if body.Ticks == nil {
		return web.Invalid("ticks: is required: a list of {\"symbol\", \"price\", \"timestamp\"}")
	}
	ticks := make([]market.Tick, len(*body.Ticks))
	for i, raw := range *body.Ticks {
		t, err := raw.tick()
		if err != nil {
			return web.Invalid("ticks[%d].%s", i, err)
		}
		ticks[i] = t
	}
	if len(ticks) > 0 {
		err := c.engine.Eval(ctx.Request.Context(), ticks)
		var order *engine.OrderError
		if errors.As(err, &order) {
			return web.Invalid("%s", order)
		}
		if err != nil {
			return err
		}
	}
	ctx.JSON(http.StatusOK, gin.H{"accepted": len(ticks)})
	return nil
}

// rawTick keeps apart what is missing and what is zero.
type rawTick struct {
	Symbol    string   `json:"symbol"`
	Price     *float64 `json:"price"`
	Timestamp string   `json:"timestamp"`
}

func (r rawTick) tick() (market.Tick, error) {
	if !market.IsEval(r.Symbol) || r.Symbol == market.EvalPrefix {
		return market.Tick{}, fmt.Errorf("symbol: %q must start with %s and a name, because other symbols get their prices from the live feed", r.Symbol, market.EvalPrefix)
	}
	if strings.ContainsFunc(r.Symbol, func(c rune) bool { return c < ' ' || c == 0x7f }) || len(r.Symbol) > 64 {
		return market.Tick{}, fmt.Errorf("symbol: %q is not a symbol of at most 64 printable characters", r.Symbol)
	}
	if r.Price == nil {
		return market.Tick{}, errors.New("price: is required")
	}
	at, err := time.Parse(time.RFC3339, r.Timestamp)
	if err != nil {
		return market.Tick{}, fmt.Errorf("timestamp: %q is not a time; write it like 2026-12-12T15:00:00.120Z", r.Timestamp)
	}
	return market.Tick{Symbol: r.Symbol, Price: *r.Price, Time: at.UTC()}, nil
}

// describe says in plain words where the JSON is wrong.
func describe(err error) string {
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) {
		return fmt.Sprintf("%s must be a %s, got a %s", wrong.Field, kindOf(wrong.Type), wrong.Value)
	}
	return "is not valid JSON: " + err.Error()
}

// kindOf names a Go type the way JSON does.
func kindOf(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Float64:
		return "number"
	case reflect.Slice:
		return "list"
	case reflect.Struct:
		return "object"
	default:
		return t.Kind().String()
	}
}
