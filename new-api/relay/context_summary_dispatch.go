package relay

import "github.com/gin-gonic/gin"

const contextSummaryDispatchKey = "context_summary_private_dispatch"

// Owned by one private summary invocation. Uninstrumented callbacks remain
// unknown; only the real Responses entry can prove it rejected before dispatch.
// Crossing an adaptor/delegation boundary is conservative: even a later local
// transport error cannot be inferred to be an unsent request.
type contextSummaryDispatch struct {
	entered   bool
	attempted bool
}

func summaryDispatchState(c *gin.Context) *contextSummaryDispatch {
	if c == nil || !c.GetBool(contextCompactionPrivateRound) {
		return nil
	}
	value, _ := c.Get(contextSummaryDispatchKey)
	state, _ := value.(*contextSummaryDispatch)
	return state
}

func enterSummaryResponses(c *gin.Context) {
	if state := summaryDispatchState(c); state != nil {
		state.entered = true
	}
}

func attemptSummaryDispatch(c *gin.Context) {
	if state := summaryDispatchState(c); state != nil {
		state.attempted = true
	}
}
