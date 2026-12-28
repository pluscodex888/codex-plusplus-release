package middleware

import "github.com/gin-gonic/gin"

// This fixed per-IP allowance is only selected AFTER the dedicated regression
// secret and exact namespace are checked. It is separate from ordinary API
// traffic and remains bounded even for a trusted maintenance worker.
func RegressionWorkerRateLimit() gin.HandlerFunc {
	return rateLimitFactory(3600, 180, "ERW")
}
