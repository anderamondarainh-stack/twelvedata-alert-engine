package alert

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"tdalert/app/httpx"
)

// Controller exposes alerts over HTTP.
type Controller struct{ svc *Service }

// NewController wires the alert endpoints.
func NewController(svc *Service) *Controller { return &Controller{svc: svc} }

// Register mounts the routes.
func (ct *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user/alerts", ct.list)
}

// ParseTime accepts RFC 3339 or unix seconds/milliseconds.
func ParseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil && n >= 0 {
		if n > 1e11 {
			return time.UnixMilli(int64(n)), nil
		}
		return time.Unix(0, int64(n*1e9)), nil
	}
	return time.Time{}, fmt.Errorf("%q is not an RFC 3339 time such as 2026-12-12T15:00:00Z", s)
}

func (ct *Controller) list(c *gin.Context) {
	var since time.Time
	if raw := c.Query("since"); raw != "" {
		t, err := ParseTime(raw)
		if err != nil {
			httpx.BadRequest(c, "since: "+err.Error())
			return
		}
		since = t
	}
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpx.BadRequest(c, "limit: must be a positive integer")
			return
		}
		limit = n
	}
	c.JSON(http.StatusOK, gin.H{"alerts": ct.svc.Since(c.Param("user"), since, limit)})
}
