package middleware

import (
	"errors"
	"log"
	"net/http"

	"github.com/QuantumNous/new-api/pkg/runtimedrain"
	"github.com/gin-gonic/gin"
)

// RuntimeDrain leaves login, health and cancellation routes available. A failed
// startup capability disables planned CLI activation, not normal model use.
func RuntimeDrain() gin.HandlerFunc {
	gate, err := runtimedrain.Default()
	if err != nil {
		log.Printf("runtime drain capability unavailable: %T", err)
	}
	return runtimeDrain(gate, runtimedrain.DefaultProcess())
}

func runtimeDrain(gate *runtimedrain.Gate, process *runtimedrain.Process) gin.HandlerFunc {
	return func(c *gin.Context) {
		release, err := process.Enter(c.Request.Context(), gate)
		if err != nil {
			if c.Request.Context().Err() != nil {
				c.Abort()
				return
			}
			if errors.Is(err, runtimedrain.ErrShuttingDown) {
				c.Header("Retry-After", "1")
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "runtime_shutting_down", "message": "Runtime is shutting down before request admission"}})
				return
			}
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "runtime_admission_unavailable", "message": "Runtime handoff admission is temporarily unavailable"}})
			return
		}
		defer release()
		c.Next()
	}
}
