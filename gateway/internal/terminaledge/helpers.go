package terminaledge

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

func contextWithTimeout(request *http.Request, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(request.Context(), timeout)
}

func formatInt64(value int64) string {
	return strconv.FormatInt(value, 10)
}
