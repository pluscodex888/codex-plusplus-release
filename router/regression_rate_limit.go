package router

import (
	"strings"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/gin-gonic/gin"
)

func regressionWorkerPath(path string) bool {
	return path == "/api/error-regressions/new-api" || strings.HasPrefix(path, "/api/error-regressions/new-api/")
}

// An authenticated archive reader must not spend the public dashboard's IP
// bucket. Its independent bounded bucket never grants authentication or replay.
func regressionAPIRateLimit() gin.HandlerFunc {
	ordinary := middleware.GlobalAPIRateLimit()
	worker := middleware.RegressionWorkerRateLimit()
	return func(c *gin.Context) {
		if regressionWorkerPath(c.Request.URL.Path) && errorregression.WorkerSecretValid(c.Request) {
			worker(c)
			return
		}
		ordinary(c)
	}
}
