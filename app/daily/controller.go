package daily

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"tdalert/app/httpx"
	"tdalert/app/market"
	"tdalert/app/rule"
	"tdalert/app/twelvedata"
)

// Rules is the part of the rule service the controller needs.
type Rules interface {
	Get(user, id string) (*rule.Rule, error)
}

// Controller exposes backtests over HTTP.
type Controller struct {
	svc   *Service
	rules Rules
}

// NewController wires the backtest endpoint.
func NewController(svc *Service, rules Rules) *Controller { return &Controller{svc: svc, rules: rules} }

// Register mounts the route.
func (ct *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user/rules/:rule/backtest", ct.backtest)
}

func (ct *Controller) backtest(c *gin.Context) {
	days := 30
	if raw := c.Query("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxDays {
			httpx.BadRequest(c, fmt.Sprintf("days: must be a whole number between 1 and %d", MaxDays))
			return
		}
		days = n
	}
	r, err := ct.rules.Get(c.Param("user"), c.Param("rule"))
	if err != nil {
		rule.NotFound(c)
		return
	}
	if !r.Backtestable() {
		httpx.BadRequest(c, fmt.Sprintf("rule %s uses indicators on the %s interval, which are computed from live ticks; "+
			"backtest runs on closed daily candles, so it takes rules made of price, %s indicators and fields",
			r.ID, r.Needs.Stream[0].Interval, market.Daily))
		return
	}
	for _, sym := range r.Symbols {
		if market.IsEval(sym) {
			httpx.BadRequest(c, fmt.Sprintf("symbol %s only exists for POST /eval/ticks and has no daily candles to backtest on", sym))
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 100*time.Second)
	defer cancel()
	firings, err := ct.svc.Backtest(ctx, r, days)
	var apiErr *twelvedata.APIError
	switch {
	case errors.Is(err, twelvedata.ErrNoKey):
		httpx.Error(c, http.StatusServiceUnavailable, "backtest needs market data and this engine has "+err.Error())
	case errors.As(err, &apiErr) && (apiErr.Code == http.StatusUnauthorized || apiErr.Code == http.StatusForbidden):
		httpx.Error(c, http.StatusServiceUnavailable, "the engine's market data key cannot read this data: "+err.Error())
	case errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 && apiErr.Code != http.StatusTooManyRequests:
		httpx.BadRequest(c, "the market data API rejected this rule: "+err.Error())
	case err != nil:
		httpx.Error(c, http.StatusBadGateway, "market data could not be fetched: "+err.Error())
	default:
		c.JSON(http.StatusOK, gin.H{"rule_id": r.ID, "days": days, "alerts": firings})
	}
}
