package lab

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"tdalert/app/httpx"
)

// Controller exposes the chaos lab: start a run, watch its audit live.
type Controller struct{ runner *Runner }

// NewController wires the lab endpoints.
func NewController(runner *Runner) *Controller { return &Controller{runner: runner} }

// Register mounts the routes.
func (ct *Controller) Register(r gin.IRouter) {
	r.GET("/lab", ct.status)
	r.POST("/lab/runs", ct.start)
}

func (ct *Controller) status(c *gin.Context) { c.JSON(http.StatusOK, ct.runner.Snapshot()) }

func (ct *Controller) start(c *gin.Context) {
	var cfg Config
	body, _ := io.ReadAll(c.Request.Body)
	if len(body) > 0 {
		if err := json.Unmarshal(body, &cfg); err != nil {
			httpx.BadRequest(c, `body: invalid JSON; send {} or {"seed": 7, "ticks": 60000, "symbols": 6, "rules": 60, "kills": 4}`)
			return
		}
	}
	if err := ct.runner.Start(cfg); errors.Is(err, ErrBusy) {
		httpx.Error(c, http.StatusConflict, err.Error())
		return
	}
	c.JSON(http.StatusAccepted, ct.runner.Snapshot())
}
