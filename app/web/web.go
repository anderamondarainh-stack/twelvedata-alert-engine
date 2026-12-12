// Package web serves the trader UI and the machine-readable API description.
// Both are embedded, so the binary is the whole deployment.
package web

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed index.html
var index []byte

//go:embed openapi.json
var openapi []byte

// Register mounts the UI at / and the API description at /openapi.json.
func Register(r gin.IRouter) {
	r.GET("/", func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", index)
	})
	r.GET("/openapi.json", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json", openapi)
	})
}
