// Package describe serves the rule editor's catalogue and the machine-readable API.
package describe

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Divyakumar3123/alert-engine/app/indicator"
	"github.com/Divyakumar3123/alert-engine/app/market"
	"github.com/Divyakumar3123/alert-engine/app/rule"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

type Controller struct {
	log     *slog.Logger
	catalog []byte
	openAPI []byte
}

// NewController builds both static responses once, from the same snapshot.
func NewController(log *slog.Logger) *Controller {
	cat := newCatalog()
	return &Controller{log: log, catalog: encode(cat), openAPI: encode(openAPI(cat))}
}

func encode(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic("invalid API description: " + err.Error())
	}
	return data
}

func (c *Controller) Register(router gin.IRouter) {
	router.GET("/catalog", web.Handle(c.log, send(c.catalog)))
	router.GET("/openapi.json", web.Handle(c.log, send(c.openAPI)))
}

func send(data []byte) web.Handler {
	return func(ctx *gin.Context) error {
		ctx.Data(http.StatusOK, "application/json; charset=utf-8", data)
		return nil
	}
}

type catalog struct {
	Operators  []rule.OperatorDoc `json:"operators"`
	Intervals  []market.Interval  `json:"intervals"`
	Indicators []indicatorView    `json:"indicators"`
	Fields     []string           `json:"fields"`
}

type indicatorView struct {
	indicator.Spec
	Live bool `json:"live"`
}

func newCatalog() catalog {
	live := make(map[string]bool)
	for _, name := range indicator.Live() {
		live[name] = true
	}
	cat := catalog{
		Operators: rule.OperatorDocs(),
		Intervals: market.Intervals(),
		Fields:    rule.FieldEndpoints(),
	}
	for _, name := range indicator.Names() {
		spec, _ := indicator.Lookup(name)
		if spec.Params == nil {
			spec.Params = []indicator.Param{}
		}
		cat.Indicators = append(cat.Indicators, indicatorView{spec, live[name]})
	}
	return cat
}
