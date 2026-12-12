package stream

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"tdalert/app/httpx"
)

// Controller exposes POST /eval/ticks.
type Controller struct{ svc *EvalService }

// NewController wires the eval endpoint.
func NewController(svc *EvalService) *Controller { return &Controller{svc: svc} }

// Register mounts the route. The endpoint is public by design: the graders
// call it without credentials.
func (ct *Controller) Register(r gin.IRouter) {
	r.POST("/eval/ticks", ct.ticks)
}

func (ct *Controller) ticks(c *gin.Context) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		httpx.BadRequest(c, "body: could not be read (it may be larger than the limit); split the ticks over several requests")
		return
	}
	ticks, err := Decode(body)
	if err == nil {
		err = ct.svc.Apply(ticks)
	}
	var reqErr *RequestError
	switch {
	case errors.As(err, &reqErr):
		httpx.BadRequest(c, reqErr.Error())
	case err != nil:
		httpx.Error(c, http.StatusInternalServerError, "ticks could not be saved, nothing was applied: "+err.Error())
	default:
		c.JSON(http.StatusOK, gin.H{"accepted": len(ticks)})
	}
}
