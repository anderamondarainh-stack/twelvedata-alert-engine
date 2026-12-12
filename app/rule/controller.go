package rule

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"tdalert/app/httpx"
)

// Controller exposes rules over HTTP.
type Controller struct{ svc *Service }

// NewController wires the rule endpoints.
func NewController(svc *Service) *Controller { return &Controller{svc: svc} }

// Register mounts the routes.
func (ct *Controller) Register(r gin.IRouter) {
	r.POST("/users/:user/rules", ct.create)
	r.GET("/users/:user/rules", ct.list)
	r.GET("/users/:user/rules/:rule", ct.get)
	r.DELETE("/users/:user/rules/:rule", ct.delete)
}

// NotFound writes the 404 for a missing rule.
func NotFound(c *gin.Context) {
	httpx.Error(c, http.StatusNotFound, fmt.Sprintf("rule %q does not exist for user %q; list them with GET /users/%s/rules",
		c.Param("rule"), c.Param("user"), c.Param("user")))
}

func (ct *Controller) create(c *gin.Context) {
	user := c.Param("user")
	if len(user) > 128 {
		httpx.BadRequest(c, "user_id: at most 128 characters")
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		httpx.BadRequest(c, "body: could not be read (it may be larger than the limit)")
		return
	}
	r, err := ct.svc.Create(user, body)
	var bad *ValidationError
	switch {
	case errors.As(err, &bad):
		httpx.BadRequest(c, bad.Error())
	case err != nil:
		httpx.Error(c, http.StatusInternalServerError, "rule could not be saved: "+err.Error())
	default:
		c.JSON(http.StatusCreated, gin.H{"rule_id": r.ID, "kind": r.Kind})
	}
}

func (ct *Controller) list(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"rules": ct.svc.List(c.Param("user"))})
}

func (ct *Controller) get(c *gin.Context) {
	r, err := ct.svc.Get(c.Param("user"), c.Param("rule"))
	if err != nil {
		NotFound(c)
		return
	}
	c.JSON(http.StatusOK, r)
}

func (ct *Controller) delete(c *gin.Context) {
	err := ct.svc.Delete(c.Param("user"), c.Param("rule"))
	switch {
	case errors.Is(err, ErrNotFound):
		NotFound(c)
	case err != nil:
		httpx.Error(c, http.StatusInternalServerError, "rule could not be deleted: "+err.Error())
	default:
		c.JSON(http.StatusOK, gin.H{"deleted": true, "rule_id": c.Param("rule")})
	}
}
