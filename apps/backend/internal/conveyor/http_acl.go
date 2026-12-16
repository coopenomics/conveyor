package conveyor

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// conveyorACLMiddleware injects Gin auth identity into the request context and enforces
// Blagorost project/component ACL on all /projects/:id* and /components/:id* routes.
func conveyorACLMiddleware(bridge *BlagoBridge) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		c.Request = c.Request.WithContext(ctx)

		id := strings.TrimSpace(c.Param("id"))
		if id == "" {
			c.Next()
			return
		}

		fullPath := c.FullPath()
		switch {
		case strings.HasPrefix(fullPath, "/api/v1/conveyor/components/:id"):
			if err := bridge.CheckComponentAccess(ctx, id); err != nil {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": err.Error()})
				return
			}
		case strings.HasPrefix(fullPath, "/api/v1/conveyor/projects/:id"):
			if err := bridge.CheckProjectAccess(ctx, id); err != nil {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": err.Error()})
				return
			}
		}
		c.Next()
	}
}
